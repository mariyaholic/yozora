//go:build windows

package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"uika-resonance/internal/art"
	"uika-resonance/internal/config"
	"uika-resonance/internal/credman"
	"uika-resonance/internal/discordipc"
	"uika-resonance/internal/localplayer"
	"uika-resonance/internal/logfile"
	"uika-resonance/internal/presence"
	"uika-resonance/internal/server"
	"uika-resonance/internal/smtc"
	"uika-resonance/internal/spotifyapi"
	"uika-resonance/internal/sysutil"
	"uika-resonance/internal/update"
	"uika-resonance/internal/version"
)

const (
	setupSpotifyPort = 8977
	setupSpotifyPath = "/spotify/callback"
	usage            = `Yozora — your music, live on your Discord profile.

Usage: Yozora.exe [serve|setup|status|doctor|install|uninstall|stop|version]

  serve        run the daemon (default)
  setup        interactive first-run setup
  status       print the current presence state
  doctor       diagnose pipes, media, art, config
  install      register autostart (HKCU Run)
  uninstall    remove autostart
  stop         quit a running Yozora, as the tray's Quit does
  version      print the version
`
)

var logOut *logfile.Writer

func capRuntimeMemory() {
	debug.SetGCPercent(20)
	debug.SetMemoryLimit(48 << 20)
	runtime.GOMAXPROCS(min(runtime.NumCPU(), 2))
	go func() {
		for range time.Tick(time.Minute) {
			debug.FreeOSMemory()
		}
	}()
}

func setupLogging(dataDir, level string) {
	dir := filepath.Join(dataDir, "logs")
	_ = os.MkdirAll(dir, 0o755)
	if w, err := logfile.Open(filepath.Join(dir, "uika-resonance.log"), 5<<20); err == nil {
		logOut = w
	}
	applyLogLevel(level)
}

func applyLogLevel(level string) {
	lv, known := logfile.ParseLevel(level)
	flags := log.LstdFlags | log.LUTC
	if lv.Source {
		flags |= log.Lmicroseconds | log.Lshortfile
	}
	log.SetFlags(flags)
	if lv.File && logOut != nil {
		log.SetOutput(io.MultiWriter(logOut, os.Stderr))
	} else {
		log.SetOutput(os.Stderr)
		if logOut != nil {
			_ = logOut.Close()
		}
	}
	if !known {
		log.Printf("log: unknown level %q, using info (choose one of %s)", level, strings.Join(logfile.Levels, ", "))
	}
}

func watchLogLevel(h *config.Holder) {
	h.OnChange(func(c *config.Config) { applyLogLevel(c.Log.Level) })
}

func artCountry(cfg *config.Config) string {
	if c := art.CountryCode(cfg.Art.Country); c != "" {
		return c
	}
	return art.CountryCode(sysutil.UserRegion())
}

func tokenOf() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate dashboard token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func Main(args []string) int {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	runErr := func(err error, msg string) int {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println(msg)
		return 0
	}
	switch cmd {
	case "serve":
		return serve()
	case "panel":
		return trayPanel()
	case "setup":
		return setup()
	case "status":
		return status()
	case "doctor":
		return doctor()
	case "install":
		return runErr(sysutil.InstallAutostart(), "autostart installed (HKCU Run)")
	case "uninstall":
		return runErr(sysutil.RemoveAutostart(), "autostart removed")
	case "stop":
		_, dataDir, _ := config.Paths()
		return runErr(sysutil.StopRunning(dashboardEndpointPath(dataDir), 5*time.Second), "Yozora stopped")
	case "version", "--version":
		fmt.Println("Yozora", version.Version)
		return 0
	case "help", "-h", "--help":
		fmt.Print(usage)
		return 0
	default:
		fmt.Fprintln(os.Stderr, "unknown command:", cmd)
		fmt.Print(usage)
		return 2
	}
}

func serve() int {
	cfgPath, dataDir, cacheDir := config.Paths()
	setupLogging(dataDir, "info")
	capRuntimeMemory()
	ok, done, err := sysutil.AcquireSingleInstance()
	if err != nil || !ok {
		log.Printf("single-instance: %v", err)
		return 1
	}
	defer done()
	if rewrote, err := sysutil.RepairAutostart(); err != nil {
		log.Printf("autostart: %v", err)
	} else if rewrote {
		log.Println("autostart: repointed at this executable")
	}
	_ = os.MkdirAll(dataDir, 0o755)
	holder, err := config.NewHolder(cfgPath)
	if err != nil {
		log.Printf("config: %v", err)
		return 1
	}
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		_ = config.Save(holder.Get(), cfgPath)
		log.Printf("config: wrote starter config to %s", cfgPath)
	}
	cfg := holder.Get()
	applyLogLevel(cfg.Log.Level)
	watchLogLevel(holder)

	res := art.New(cacheDir, int64(cfg.Art.CacheMB)<<20)
	res.SetCountry(artCountry(cfg))
	holder.OnChange(func(c *config.Config) { res.SetCountry(artCountry(c)) })
	if base, err := res.StartServer(cfg.Art.Port); err != nil {
		log.Printf("art server: %v (SMTC art disabled)", err)
	} else {
		log.Printf("art server: %s", base)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go holder.Watch(ctx.Done())

	w := smtc.NewWatcher(time.Duration(cfg.Sources.PollMS) * time.Millisecond)
	w.OnError(func(err error) { log.Printf("smtc: %v", err) })
	go w.Run(ctx)

	spotify := spotifyapi.NewManager()
	if cfg.Spotify.Mode == "api" && cfg.Spotify.ClientID != "" {
		spotify.Start(cfg.Spotify.ClientID, cfg.Spotify.Market, time.Duration(cfg.Spotify.PollSecs)*time.Second)
		log.Printf("spotify: api mode (poll %ds)", cfg.Spotify.PollSecs)
	}
	go func() { <-ctx.Done(); spotify.Stop() }()

	eng := presence.New(holder, res, w.Out, spotify.Out(), dataDir)
	eng.LocalPlayers = localplayer.Enumerate
	upd := update.New(version.Version, filepath.Join(dataDir, "update.json"), func() bool { return holder.Get().Update.Check })
	if upd.Active() {
		go upd.Run(ctx)
	}
	deps := server.Deps{
		Engine: eng, Cfg: holder, CfgPath: cfgPath, DiscordApp: cfg.Discord.AppName,
		Spotify: spotify, SpotifyLink: &spotifyapi.Link{}, OpenURL: openURL, Update: upd,
	}
	initDev(eng, &deps, dataDir)
	panelLive := false
	if cfg.Server.Enabled {
		if tok, err := tokenOf(); err != nil {
			log.Printf("dashboard: %v", err)
		} else {
			deps.Token = tok
			if base, err := server.Start(deps, cfg.Server.Port); err == nil {
				log.Printf("dashboard: %s (session token redacted)", base)
				ep := dashboardEndpointPath(dataDir)
				if err := writeDashboardEndpoint(ep, dashboardEndpoint{BaseURL: base, Token: tok, PID: os.Getpid()}); err == nil {
					defer os.Remove(ep)
				} else {
					log.Printf("dashboard: endpoint file: %v", err)
				}
				fmt.Printf("Dashboard URL (session token; do not share): %s?t=%s\n", base, tok)
				panelLive = true
			} else {
				log.Printf("dashboard: %v", err)
			}
		}
	}
	defer startDaemonTray(holder, stop, dataDir, panelLive, eng, upd, deps.Dev)()
	log.Printf("Yozora serving — config: %s", cfgPath)
	eng.Run(ctx)
	log.Println("bye")
	return 0
}

func status() int {
	_, dataDir, _ := config.Paths()
	b, err := os.ReadFile(filepath.Join(dataDir, "state.json"))
	if err != nil {
		fmt.Println("no state yet — is the daemon running? (serve, then check again)")
		return 1
	}
	var s presence.Status
	if err := json.Unmarshal(b, &s); err != nil {
		fmt.Println("bad state file:", err)
		return 1
	}
	fmtSec := func(sec float64) string { t := int(sec + 0.5); return fmt.Sprintf("%d:%02d", t/60, t%60) }
	fmt.Printf("discord: %v  playing: %v  source: %s\ntitle:   %s\nartist:  %s\nalbum:   %s\ntime:    %s / %s\n",
		s.Connected, s.Playing, s.Source, s.Title, s.Artist, s.Album, fmtSec(s.Elapsed), fmtSec(s.Duration))
	if !s.LastSend.IsZero() {
		fmt.Printf("sent:    %s (%d sends)\n", s.LastSend.Format(time.RFC3339), s.Sends)
	}
	if s.LastErr != "" {
		fmt.Printf("error:   %s\n", s.LastErr)
	}
	return 0
}

func doctor() int {
	cfgPath, dataDir, cacheDir := config.Paths()
	fmt.Printf("== Yozora doctor ==\nversion: %s\nconfig: %s\n", version.Version, cfgPath)
	if _, err := os.Stat(cfgPath); err != nil {
		fmt.Println("  (missing — defaults in use)")
	} else if _, err := config.Load(cfgPath); err != nil {
		fmt.Println("  FAIL config parse:", err)
	} else {
		fmt.Println("  ok")
	}
	cfg, _ := config.Load(cfgPath)
	if cfg.Discord.ClientID == "" {
		fmt.Println("discord client_id: MISSING (run `Yozora.exe setup`)")
	} else {
		fmt.Printf("discord client_id: %s…\n", cfg.Discord.ClientID[:min(6, len(cfg.Discord.ClientID))])
	}
	fmt.Print("discord pipes: ")
	if t, err := discordipc.Dial(); err == nil {
		fmt.Println("found (Discord running)")
		t.Close()
	} else {
		fmt.Println("none — start Discord")
	}
	fmt.Print("smtc: ")
	if m, err := smtc.Connect(); err != nil {
		fmt.Println("FAIL", err)
	} else {
		if trs, err := m.Sessions(); err != nil {
			fmt.Println("FAIL", err)
		} else {
			fmt.Printf("ok, %d session(s)\n", len(trs))
			for _, t := range trs {
				fmt.Printf("  [%s] %s — %s (%s)\n", smtc.FriendlyName(t.AppID), t.Artist, t.Title, t.StatusName())
			}
		}
		m.Close()
	}
	fmt.Print("itunes search: ")
	r := art.New(filepath.Join(os.TempDir(), "uika-probe"), 1<<20)
	_, _ = r.StartServer(0)
	if l := r.Resolve(art.Track{Source: "probe", Title: "Bohemian Rhapsody", Artist: "Queen"}, "cdn"); l.ImageURL != "" {
		fmt.Println("ok", l.ImageURL[:min(60, len(l.ImageURL))]+"…")
	} else {
		fmt.Println("FAIL (offline?)")
	}
	fmt.Printf("art cache: %s\ndata dir:  %s\nautostart: %v\n", cacheDir, dataDir, sysutil.AutostartEnabled())
	if spotifyapi.HasRefreshToken() {
		fmt.Println("spotify: refresh token stored (api mode available)")
	} else {
		fmt.Println("spotify: system mode (no Web API token stored)")
	}
	return 0
}

func setup() int {
	cfgPath, _, _ := config.Paths()
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Println("config error:", err)
		return 1
	}
	rd := bufio.NewReader(os.Stdin)
	fmt.Println("== Yozora setup ==\n1) Discord Rich Presence is preconfigured for Yozora.\n   Press Enter to keep it, or enter your own Application ID to use a different app.")
	prompt := func(label, def string) string {
		fmt.Printf("%s [%s]: ", label, def)
		line, _ := rd.ReadString('\n')
		if line = strings.TrimRight(line, "\r\n "); line == "" {
			return def
		}
		return line
	}
	if cfg.Discord.ClientID = prompt("Discord Application ID (Enter keeps Yozora)", cfg.Discord.ClientID); strings.TrimRight(cfg.Discord.ClientID, "\r\n ") == "" {
		fmt.Println("client_id is required for presence to appear.")
		return 1
	}
	fmt.Printf("\n2) Optional: Spotify Web API for richer data (track links, exact art).\n   Needs your own Spotify developer app (client ID only, no secret). Leave blank to skip.\n   Add this Redirect URI to the app first: http://127.0.0.1:%d%s\n", setupSpotifyPort, setupSpotifyPath)
	if cid := strings.TrimRight(prompt("Spotify client ID", ""), "\r\n "); cid != "" {
		if !spotifyapi.ValidClientID(cid) {
			fmt.Println("spotify setup failed: a client ID is 32 characters, 0-9 and a-f")
		} else if err := connectSpotifyTerminal(cid); err != nil {
			fmt.Println("spotify setup failed:", err)
		} else {
			cfg.Spotify.Mode, cfg.Spotify.ClientID = "api", cid
			_ = credman.Delete("spotify-secret")
			fmt.Println("spotify: connected (refresh token stored in Credential Manager)")
		}
	}
	if err := config.Save(cfg, cfgPath); err != nil {
		fmt.Println("save config:", err)
		return 1
	}
	fmt.Printf("saved %s\nStart the daemon with: Yozora.exe serve\n", cfgPath)
	return 0
}

func connectSpotifyTerminal(clientID string) error {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", setupSpotifyPort))
	if err != nil {
		return fmt.Errorf("port %d is busy: %w", setupSpotifyPort, err)
	}
	return runSpotifyLink(&spotifyapi.Link{}, clientID, ln, func(u string) {
		fmt.Printf("Opening browser for Spotify authorization. If it does not open, visit:\n%s\n", u)
		openBrowser(u)
	}, spotifyapi.PKCEFlowTTL)
}

func runSpotifyLink(link *spotifyapi.Link, clientID string, ln net.Listener, open func(string), wait time.Duration) error {
	defer ln.Close()
	authURL, err := link.Begin(clientID, "http://"+ln.Addr().String()+setupSpotifyPath)
	if err != nil {
		return err
	}
	done, mux := make(chan error, 1), http.NewServeMux()
	mux.HandleFunc(setupSpotifyPath, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		_, err := link.Complete(q.Get("state"), q.Get("code"), q.Get("error"))
		if errors.Is(err, spotifyapi.ErrStateMismatch) || errors.Is(err, spotifyapi.ErrNoPendingFlow) {
			http.Error(w, "invalid state", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if err != nil {
			fmt.Fprintln(w, "Yozora: Spotify was not connected. See the terminal.")
		} else {
			fmt.Fprintln(w, "Yozora: Spotify connected. You can close this tab.")
		}
		select {
		case done <- err:
		default:
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	defer srv.Close()
	go func() { _ = srv.Serve(ln) }()
	open(authURL)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		link.Cancel()
		return errors.New("timed out waiting for authorization")
	}
}

func openURL(raw string) error {
	if u, err := url.Parse(raw); err != nil || u.Scheme != "https" {
		return errors.New("only https URLs open in the browser")
	}
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", raw).Start()
}

func openBrowser(raw string) {
	if _, err := url.Parse(raw); err == nil {
		if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", raw).Start(); err != nil {
			fmt.Println("open browser failed:", err, "— visit:", raw)
		}
	}
}
