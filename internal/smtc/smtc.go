//go:build windows

package smtc

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"uika-resonance/internal/wrt"
)

const (
	classManager    = "Windows.Media.Control.GlobalSystemMediaTransportControlsSessionManager"
	classDataReader = "Windows.Storage.Streams.DataReader"

	iidStatics    = "2050c4ee-11a0-57de-aed7-c97c70338245"
	iidManager    = "cace8eac-e86e-504a-ab31-5ff8ff1bce49"
	iidSession    = "7148c835-9b14-5ae2-ab85-dc9b1c14e1a8"
	iidMediaProps = "68856cf6-adb4-54b2-ac16-05837907acb6"
	iidRAS        = "905a0fe1-bc53-11df-8c49-001e4fc686da"
	iidDataRdrFac = "d7527847-57da-4e15-914c-06806699a098"
	iidRASWCT     = "cc254827-4b3d-438f-9232-10c76bc7e038"

	StatusClosed        = 0
	StatusOpened        = 1
	StatusChang         = 2
	StatusStop          = 3
	StatusPlay          = 4
	StatusPaused        = 5
	DefaultIdleInterval = 5 * time.Second
	DefaultIdleAfter    = time.Minute
)

var (
	statusNames          = [...]string{"closed", "opened", "changing", "stopped", "playing", "paused"}
	iidAsyncOpManager    = sync.OnceValue(func() *wrt.GUID { return wrt.AsyncOperationIID(wrt.SigClass(classManager, iidManager)) })
	iidAsyncOpMediaProps = sync.OnceValue(func() *wrt.GUID {
		return wrt.AsyncOperationIID(wrt.SigClass("Windows.Media.Control.GlobalSystemMediaTransportControlsSessionMediaProperties", iidMediaProps))
	})
	iidAsyncOpRASWCT = sync.OnceValue(func() *wrt.GUID { return wrt.AsyncOperationIID(wrt.SigInterface(iidRASWCT)) })
	iidAsyncOpU32    = sync.OnceValue(func() *wrt.GUID { return wrt.AsyncOperationIID(wrt.SigU32()) })
	iidVectorSession = sync.OnceValue(func() *wrt.GUID {
		return wrt.VectorViewIID(wrt.SigClass("Windows.Media.Control.GlobalSystemMediaTransportControlsSession", iidSession))
	})
	managerStatics    factoryCache
	dataReaderStatics factoryCache
)

type Track struct {
	AppID, Title, Subtitle, Artist, AlbumTitle, AlbumArtist string
	TrackNumber                                             int32
	Playing                                                 bool
	Status                                                  int32
	PositionSec, StartSec, DurationSec                      float64
	LastUpdated                                             time.Time
	Thumb                                                   func() ([]byte, error)
}

func (t Track) StatusName() string {
	if t.Status >= 0 && int(t.Status) < len(statusNames) {
		return statusNames[t.Status]
	}
	return "closed"
}

type idleBackoff struct {
	active, idle, after time.Duration
	quietSince          time.Time
	slow                bool
}

func (b *idleBackoff) observe(now time.Time, busy bool) (time.Duration, bool) {
	if busy || b.idle <= b.active {
		was := b.slow
		b.quietSince, b.slow = time.Time{}, false
		return b.active, was
	}
	if b.quietSince.IsZero() {
		b.quietSince = now
	}
	if !b.slow && now.Sub(b.quietSince) >= b.after {
		b.slow = true
		return b.idle, true
	}
	if b.slow {
		return b.idle, false
	}
	return b.active, false
}

type Manager struct {
	mu  sync.RWMutex
	mgr *wrt.Object
}

type factoryCache struct {
	mu   sync.Mutex
	obj  *wrt.Object
	done bool
}

func (c *factoryCache) get(load func() (*wrt.Object, error)) (*wrt.Object, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		return c.obj, nil
	}
	obj, err := load()
	if err != nil {
		return nil, err
	}
	c.obj, c.done = obj, true
	return obj, nil
}

func (c *factoryCache) getFactory(class, iid string) (*wrt.Object, error) {
	return c.get(func() (*wrt.Object, error) { return wrt.GetActivationFactory(class, wrt.MustGUID(iid)) })
}

func awaitObject(obj *wrt.Object, slot int, timeout time.Duration, iid *wrt.GUID, label string) (*wrt.Object, error) {
	op, err := wrt.CallAsync(obj, slot, timeout)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	defer op.Release()
	var raw unsafe.Pointer
	if err := wrt.GetResults(op, iid, unsafe.Pointer(&raw)); err != nil {
		return nil, fmt.Errorf("%s results: %w", label, err)
	}
	if raw == nil {
		return nil, fmt.Errorf("%s: null", label)
	}
	return wrt.NewObject(raw), nil
}

func Connect() (*Manager, error) {
	runtime.LockOSThread()
	if err := wrt.ComInit(); err != nil {
		return nil, err
	}
	statics, err := managerStatics.getFactory(classManager, iidStatics)
	if err != nil {
		return nil, err
	}
	mgr, err := awaitObject(statics, 6, 5*time.Second, iidAsyncOpManager(), "smtc: RequestAsync")
	if err != nil {
		return nil, err
	}
	return &Manager{mgr: mgr}, nil
}

func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mgr != nil {
		m.mgr.Release()
		m.mgr = nil
	}
}

type Watcher struct {
	Interval, IdleInterval, IdleAfter time.Duration
	Out                               chan []Track
	onErr                             func(error)
}

func NewWatcher(interval time.Duration) *Watcher {
	return &Watcher{Interval: interval, IdleInterval: DefaultIdleInterval, IdleAfter: DefaultIdleAfter, Out: make(chan []Track, 1)}
}
func (w *Watcher) OnError(f func(error)) { w.onErr = f }

func publishLatest(out chan []Track, tracks []Track) {
	select {
	case out <- tracks:
		return
	default:
	}
	select {
	case <-out:
	default:
	}
	select {
	case out <- tracks:
	default:
	}
}

func (w *Watcher) Run(ctx context.Context) {
	runtime.LockOSThread()
	for ctx.Err() == nil {
		m, err := Connect()
		if err != nil {
			if w.onErr != nil {
				w.onErr(err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
			continue
		}
		tick, idle := time.NewTicker(w.Interval), idleBackoff{active: w.Interval, idle: w.IdleInterval, after: w.IdleAfter}
		for ctx.Err() == nil {
			tracks, err := m.Sessions()
			if err != nil {
				if w.onErr != nil {
					w.onErr(err)
				}
				break
			}
			publishLatest(w.Out, tracks)
			if d, changed := idle.observe(time.Now(), len(tracks) > 0); changed {
				tick.Reset(d)
			}
			select {
			case <-ctx.Done():
			case <-tick.C:
			}
		}
		tick.Stop()
		m.Close()
	}
}

func ReadThumbnail(ref *wrt.Object) ([]byte, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := wrt.ComInit(); err != nil {
		return nil, err
	}
	stream, err := awaitObject(ref, 6, 5*time.Second, iidAsyncOpRASWCT(), "smtc thumb: open")
	if err != nil {
		return nil, err
	}
	defer stream.Release()
	ras, err := stream.QueryInterface(wrt.MustGUID(iidRAS))
	if err != nil {
		return nil, fmt.Errorf("smtc thumb: QI IRandomAccessStream: %w", err)
	}
	defer ras.Release()
	size, err := wrt.CallU64Getter(ras, 6)
	if err != nil || size == 0 || size > 16<<20 {
		return nil, fmt.Errorf("smtc thumb: bad size %d: %w", size, err)
	}
	var inRaw, rdrRaw unsafe.Pointer
	if _, err := wrt.VtCall(ras, 8, 0, uintptr(unsafe.Pointer(&inRaw))); err != nil || inRaw == nil {
		return nil, fmt.Errorf("smtc thumb: input stream: %w", err)
	}
	inStream := wrt.NewObject(inRaw)
	defer inStream.Release()
	factory, err := dataReaderStatics.getFactory(classDataReader, iidDataRdrFac)
	if err != nil {
		return nil, err
	}
	if _, err := wrt.VtCall(factory, 6, inStream.RawPtr(), uintptr(unsafe.Pointer(&rdrRaw))); err != nil || rdrRaw == nil {
		return nil, fmt.Errorf("smtc thumb: CreateDataReader: %w", err)
	}
	reader := wrt.NewObject(rdrRaw)
	defer reader.Release()
	buf := make([]byte, 0, size)
	for uint64(len(buf)) < size {
		rem := size - uint64(len(buf))
		op2, err := wrt.CallAsyncObj(reader, 29, uintptr(rem), 5*time.Second)
		if err != nil {
			return nil, fmt.Errorf("smtc thumb: load: %w", err)
		}
		var loaded uint32
		resErr := wrt.GetResults(op2, iidAsyncOpU32(), unsafe.Pointer(&loaded))
		op2.Release()
		if resErr != nil {
			return nil, fmt.Errorf("smtc thumb: load results: %w", resErr)
		}
		if loaded == 0 {
			break
		}
		if uint64(loaded) > rem {
			return nil, fmt.Errorf("smtc thumb: bad loaded %d", loaded)
		}
		chunk := make([]byte, loaded)
		if _, err := wrt.VtCall(reader, 14, uintptr(loaded), uintptr(unsafe.Pointer(&chunk[0]))); err != nil {
			return nil, fmt.Errorf("smtc thumb: read: %w", err)
		}
		buf = append(buf, chunk...)
	}
	if len(buf) == 0 {
		return nil, fmt.Errorf("smtc thumb: empty")
	}
	return buf, nil
}

func (m *Manager) eachSession(fn func(i uint32, sess *wrt.Object) bool) error {
	if m == nil {
		return fmt.Errorf("smtc: not connected")
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.mgr == nil {
		return fmt.Errorf("smtc: not connected")
	}
	vec, err := wrt.CallObjectGetter(m.mgr, 7)
	if err != nil {
		return err
	}
	defer vec.Release()
	views, err := vec.QueryInterface(iidVectorSession())
	if err != nil {
		return fmt.Errorf("smtc: QI IVectorView<Session>: %w", err)
	}
	defer views.Release()
	n, err := wrt.CallU32Getter(views, 7)
	if err != nil {
		return err
	}
	for i := uint32(0); i < n; i++ {
		var raw unsafe.Pointer
		if _, err := wrt.VtCall(views, 6, uintptr(i), uintptr(unsafe.Pointer(&raw))); err != nil || raw == nil {
			continue
		}
		sess := wrt.NewObject(raw)
		next := fn(i, sess)
		sess.Release()
		if !next {
			break
		}
	}
	return nil
}

func (m *Manager) Sessions() ([]Track, error) {
	var tracks []Track
	err := m.eachSession(func(i uint32, sess *wrt.Object) bool {
		if tr, err := m.session(sess); err == nil {
			tracks = append(tracks, tr)
		} else {
			log.Printf("smtc: session %d: %v", i, err)
		}
		return true
	})
	return tracks, err
}

func (m *Manager) thumbnail(appID, title string) ([]byte, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := wrt.ComInit(); err != nil {
		return nil, err
	}
	var fallbackData []byte
	var thumbErr error
	found := false
	err := m.eachSession(func(_ uint32, sess *wrt.Object) bool {
		if id, idErr := wrt.CallStringGetter(sess, 6); idErr != nil || id != appID {
			return true
		}
		found = true
		mp, err := awaitObject(sess, 7, 3*time.Second, iidAsyncOpMediaProps(), "media properties")
		if err != nil {
			thumbErr = err
			return true
		}
		sessTitle, _ := wrt.CallStringGetter(mp, 6)
		ref, err := wrt.CallObjectGetter(mp, 15)
		mp.Release()
		if err != nil {
			thumbErr = err
			return true
		}
		data, err := ReadThumbnail(ref)
		ref.Release()
		if err != nil || len(data) == 0 {
			if err != nil {
				thumbErr = err
			}
			return true
		}
		if title != "" && sessTitle == title {
			fallbackData = data
			return false
		}
		if len(fallbackData) == 0 {
			fallbackData = data
		}
		return title != ""
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("smtc thumb: session %q gone", appID)
	}
	if len(fallbackData) > 0 {
		return fallbackData, nil
	}
	if thumbErr != nil {
		return nil, thumbErr
	}
	return nil, fmt.Errorf("smtc thumb: empty")
}

func (m *Manager) session(sess *wrt.Object) (Track, error) {
	appID, err := wrt.CallStringGetter(sess, 6)
	if err != nil {
		return Track{}, err
	}
	t := Track{AppID: appID}
	if pb, err := wrt.CallObjectGetter(sess, 9); err == nil {
		t.Status, _ = wrt.CallI32Getter(pb, 7)
		pb.Release()
		t.Playing = t.Status == StatusPlay
	}
	if tp, err := wrt.CallObjectGetter(sess, 8); err == nil {
		start, _ := wrt.CallI64Getter(tp, 6)
		end, _ := wrt.CallI64Getter(tp, 7)
		pos, _ := wrt.CallI64Getter(tp, 10)
		lu, _ := wrt.CallI64Getter(tp, 11)
		tp.Release()
		t.StartSec = float64(start) / 1e7
		t.DurationSec = max(float64(end)/1e7-t.StartSec, 0)
		t.PositionSec, t.LastUpdated = float64(pos)/1e7, filetimeToTime(lu)
	}
	mp, err := awaitObject(sess, 7, 3*time.Second, iidAsyncOpMediaProps(), "media properties")
	if err != nil {
		return t, err
	}
	defer mp.Release()
	t.Title, _ = wrt.CallStringGetter(mp, 6)
	t.Subtitle, _ = wrt.CallStringGetter(mp, 7)
	t.AlbumArtist, _ = wrt.CallStringGetter(mp, 8)
	t.Artist, _ = wrt.CallStringGetter(mp, 9)
	t.AlbumTitle, _ = wrt.CallStringGetter(mp, 10)
	t.TrackNumber, _ = wrt.CallI32Getter(mp, 11)
	if ref, err := wrt.CallObjectGetter(mp, 15); err == nil {
		ref.Release()
		var thumbMu sync.Mutex
		var cached []byte
		var fetched bool
		title := t.Title
		t.Thumb = func() ([]byte, error) {
			thumbMu.Lock()
			defer thumbMu.Unlock()
			if fetched {
				return cached, nil
			}
			b, err := m.thumbnail(appID, title)
			if err != nil || len(b) == 0 {
				return b, err
			}
			cached, fetched = b, true
			return cached, nil
		}
	}
	return t, nil
}

func filetimeToTime(v int64) time.Time {
	const epochDelta = 116444736000000000
	if v <= epochDelta {
		return time.Time{}
	}
	return time.Unix((v-epochDelta)/1e7, ((v-epochDelta)%1e7)*100).UTC()
}
