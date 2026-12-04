//go:build windows

package art

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Lookup struct{ DiscordURL, ImageURL, ListenURL, Via string }
type ituEntry struct {
	l   Lookup
	exp time.Time
}
type Resolver struct {
	httpClient                                       *http.Client
	cacheDir, baseURL, itunesURL, deezerURL, country string
	cacheMax                                         int64
	mu                                               sync.Mutex
	itu                                              map[string]ituEntry
	files                                            map[string]int64
	cacheWarned                                      bool
	insrt, defOnce                                   sync.Once
	defURL                                           string
}

func New(cacheDir string, cacheMaxBytes int64) *Resolver {
	return &Resolver{
		httpClient: &http.Client{Timeout: 8 * time.Second},
		itunesURL:  "https://itunes.apple.com/search", deezerURL: "https://api.deezer.com/search",
		country: DefaultCountry, cacheDir: cacheDir, cacheMax: cacheMaxBytes,
		itu: map[string]ituEntry{}, files: map[string]int64{},
	}
}

func keyOf(parts ...string) string {
	h := sha1.Sum([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:])
}

func (r *Resolver) initCache() {
	r.insrt.Do(func() {
		dir, err := os.Open(r.cacheDir)
		if err != nil {
			log.Printf("art: cannot inspect cache; disk budget may be exceeded: %v", err)
			return
		}
		defer dir.Close()
		r.mu.Lock()
		defer r.mu.Unlock()
		for {
			entries, err := dir.ReadDir(64)
			for _, entry := range entries {
				name, ext := entry.Name(), filepath.Ext(entry.Name())
				stem := strings.TrimSuffix(name, ext)
				if entry.IsDir() || (ext != ".png" && ext != ".jpg" && ext != ".webp") || len(stem) != 40 {
					continue
				}
				if _, err := hex.DecodeString(stem); err != nil {
					continue
				}
				if info, infoErr := entry.Info(); infoErr != nil {
					if !os.IsNotExist(infoErr) {
						r.warnCacheLocked(infoErr)
					}
				} else if info.Mode().IsRegular() {
					r.files[name] = info.Size()
					r.trimLocked()
				}
			}
			if err != nil {
				if err != io.EOF {
					r.warnCacheLocked(err)
				}
				break
			}
		}
	})
}

func (r *Resolver) warnCacheLocked(err error) {
	if !r.cacheWarned {
		log.Printf("art: cannot enforce disk cache budget: %v", err)
		r.cacheWarned = true
	}
}

func (r *Resolver) trimLocked() { r.trimLockedLimit(4096, os.Remove) }

func (r *Resolver) trimLockedLimit(limit int, remove func(string) error) {
	type ent struct {
		name string
		mod  time.Time
		sz   int64
	}
	var total int64
	for _, sz := range r.files {
		total += sz
	}
	if total <= r.cacheMax && len(r.files) <= limit {
		return
	}
	ents, total := make([]ent, 0, len(r.files)), 0
	for name := range r.files {
		if st, err := os.Stat(filepath.Join(r.cacheDir, name)); err == nil {
			ents = append(ents, ent{name, st.ModTime(), st.Size()})
			total += st.Size()
		} else {
			if !os.IsNotExist(err) {
				r.warnCacheLocked(err)
			}
			delete(r.files, name)
		}
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].mod.Before(ents[j].mod) })
	for _, e := range ents {
		if total <= r.cacheMax && len(r.files) <= limit {
			break
		}
		if err := remove(filepath.Join(r.cacheDir, e.name)); err != nil && !os.IsNotExist(err) {
			r.warnCacheLocked(err)
		}
		total -= e.sz
		delete(r.files, e.name)
	}
}

type Track struct {
	Source, Title, Artist, Album, ArtURL string
	Thumb                                func() ([]byte, error)
}

func (r *Resolver) Resolve(t Track, prefer string) Lookup {
	if t.Source == "youtubemusic" {
		return r.ResolveLocal(t)
	}
	if t.ArtURL != "" {
		return Lookup{ImageURL: t.ArtURL, Via: "spotify"}
	}
	key := keyOf(t.Source, t.Title, t.Artist, t.Album)
	if t.Source == "browser" {
		if l := r.localArt(t, key); l.ImageURL != "" {
			return l
		}
		return Lookup{Via: "default"}
	}
	first, second := func() Lookup { return r.catalogArt(t, key) }, func() Lookup { return r.localArt(t, key) }
	if prefer == "smtc" {
		first, second = second, first
	}
	if l := first(); l.ImageURL != "" {
		return l
	}
	if l := second(); l.ImageURL != "" {
		return l
	}
	return Lookup{Via: "default"}
}

func (r *Resolver) ResolveLocal(t Track) Lookup {
	l := r.localArt(t, keyOf(t.Source, t.Title, t.Artist, t.Album))
	if t.Source == "youtubemusic" {
		l.DiscordURL = YouTubeMusicSymbolURL
		if l.ImageURL == "" {
			l.Via = "symbol"
		}
	}
	return l
}

func (r *Resolver) catalogArt(t Track, key string) Lookup {
	if l := r.itunesArt(t, key); l.ImageURL != "" {
		return l
	}
	return r.deezerArt(t)
}

func (r *Resolver) localArt(t Track, key string) Lookup {
	if t.Thumb == nil || r.baseURL == "" {
		return Lookup{}
	}
	data, err := t.Thumb()
	if err != nil || len(data) == 0 {
		log.Printf("art: smtc thumbnail: %v", err)
		return Lookup{}
	}
	ext := ".png"
	if len(data) > 2 && data[0] == 0xFF && data[1] == 0xD8 {
		ext = ".jpg"
	} else if len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		ext = ".webp"
	}
	name := key + ext
	if int64(len(data)) > r.cacheMax || os.MkdirAll(r.cacheDir, 0o755) != nil {
		return Lookup{}
	}
	r.initCache()
	r.mu.Lock()
	defer r.mu.Unlock()
	if os.WriteFile(filepath.Join(r.cacheDir, name), data, 0o644) == nil {
		r.files[name] = int64(len(data))
		r.trimLocked()
		if _, ok := r.files[name]; ok {
			return Lookup{ImageURL: r.baseURL + "/art/" + name, Via: "smtc"}
		}
	}
	return Lookup{}
}

func (r *Resolver) cachedLookup(key string) (Lookup, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.itu[key]; ok && time.Now().Before(e.exp) {
		return e.l, true
	}
	return Lookup{}, false
}

func (r *Resolver) itunesArt(t Track, key string) Lookup {
	if strings.TrimSpace(t.Title) == "" {
		return Lookup{}
	}
	country := r.Country()
	key = keyOf("itunes", country, key)
	if l, ok := r.cachedLookup(key); ok {
		return l
	}
	rawTerm := strings.TrimSpace(t.Title + " " + t.Artist)
	l, ok := r.queryITunes(rawTerm, country)
	if !ok {
		return Lookup{}
	}
	if l.ImageURL == "" {
		if cleaned := cleanCatalogTerm(t.Title, t.Artist); cleaned != "" && cleaned != rawTerm {
			if l, ok = r.queryITunes(cleaned, country); !ok {
				return Lookup{}
			}
		}
	}
	r.remember(key, l)
	return l
}

func (r *Resolver) getJSON(rawURL, label string, dst any) bool {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return false
	}
	resp, err := r.httpClient.Do(req)
	if err != nil {
		log.Printf("art: %s: %v", label, err)
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("art: %s: status %d", label, resp.StatusCode)
		return false
	}
	return json.NewDecoder(resp.Body).Decode(dst) == nil
}

func (r *Resolver) queryITunes(term, country string) (Lookup, bool) {
	q := url.Values{"term": {term}, "media": {"music"}, "limit": {"1"}, "country": {country}}
	var out struct {
		Results []struct {
			ArtworkURL100 string `json:"artworkUrl100"`
			TrackViewURL  string `json:"trackViewUrl"`
		} `json:"results"`
	}
	if !r.getJSON(r.itunesURL+"?"+q.Encode(), "itunes", &out) {
		return Lookup{}, false
	}
	if len(out.Results) > 0 {
		if raw := strings.TrimSpace(out.Results[0].ArtworkURL100); raw != "" {
			if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
				return Lookup{ImageURL: strings.Replace(raw, "100x100bb", "600x600bb", 1), ListenURL: out.Results[0].TrackViewURL, Via: "itunes"}, true
			}
		}
	}
	return Lookup{}, true
}

func (r *Resolver) remember(key string, l Lookup) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.itu[key] = ituEntry{l, time.Now().Add(24 * time.Hour)}
	if len(r.itu) > 128 {
		for k := range r.itu {
			delete(r.itu, k)
			if len(r.itu) <= 96 {
				break
			}
		}
	}
}

func (r *Resolver) StartServer(port int) (string, error) {
	_ = os.MkdirAll(r.cacheDir, 0o755)
	r.initCache()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return "", err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/art/", func(w http.ResponseWriter, req *http.Request) {
		name := filepath.Base(req.URL.Path)
		if !strings.HasSuffix(name, ".png") && !strings.HasSuffix(name, ".jpg") && !strings.HasSuffix(name, ".webp") {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=86400")
		http.ServeFile(w, req, filepath.Join(r.cacheDir, name))
	})
	go func() { _ = (&http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}).Serve(ln) }()
	r.baseURL = "http://127.0.0.1:" + strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	return r.baseURL, nil
}

func (r *Resolver) DefaultURL() string {
	if r.baseURL == "" {
		return ""
	}
	r.defOnce.Do(func() {
		p := filepath.Join(r.cacheDir, "default.png")
		if _, err := os.Stat(p); err != nil {
			img := image.NewRGBA(image.Rect(0, 0, 512, 512))
			for y := 0; y < 512; y++ {
				for x := 0; x < 512; x++ {
					v := uint8(38 + (x+y)*90/1024)
					img.Set(x, y, color.RGBA{212 - v/3, 168 - v/3, 67, 255})
				}
			}
			if f, err := os.Create(p); err == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
		r.defURL = r.baseURL + "/art/default.png"
	})
	return r.defURL
}
