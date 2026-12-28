package center

import (
	"context"
	"errors"
	"html"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (s *server) registerInference(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/models", s.infer)
	mux.HandleFunc("POST /v1/chat/completions", s.infer)
	mux.HandleFunc("POST /v1/responses", s.infer)
}

// A dedicated listener never serves the console. Only trust the TCP peer, not forwarded headers.
func (s *server) lanAPI() http.Handler {
	mux := http.NewServeMux()
	s.registerInference(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addr, err := netip.ParseAddrPort(r.RemoteAddr)
		ip := addr.Addr().Unmap()
		if err != nil || (!ip.IsPrivate() && !ip.IsLoopback()) {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *server) web() http.Handler { return s.console(false) }

// The listener selects the security boundary; never choose it from proxy headers.
func (s *server) console(lan bool) http.Handler {
	origin := s.consoleOrigin(lan)
	api := http.NewServeMux()
	api.HandleFunc("POST /api/v1/nodes/{id}/pair", s.pairHost)
	api.HandleFunc("POST /api/v1/nodes/{id}/enrollment", s.readEnrollment)
	api.HandleFunc("POST /api/v1/nodes/{id}/reissue", s.reissueEnrollment)
	api.HandleFunc("GET /api/v1/nodes", s.nodes)
	api.HandleFunc("POST /api/v1/nodes", s.create)
	api.HandleFunc("PUT /api/v1/nodes/{id}/name", s.renameNode)
	api.HandleFunc("PUT /api/v1/nodes/{id}/remark", s.setNodeRemark)
	api.HandleFunc("PATCH /api/v1/nodes/{id}", s.update)
	api.HandleFunc("DELETE /api/v1/nodes/{id}", s.update)
	api.HandleFunc("GET /api/v1/nodes/{id}/install", s.install)
	api.HandleFunc("POST /api/v1/nodes/{id}/check", s.checkNode)
	api.HandleFunc("POST /api/v1/nodes/{id}/upgrade", s.upgradeNode)
	api.HandleFunc("POST /api/v1/nodes/{id}/confirm", s.confirm)
	api.HandleFunc("PUT /api/v1/nodes/{id}/ssh", s.configure)
	api.HandleFunc("POST /api/v1/nodes/{id}/terminal", s.issue)
	api.HandleFunc("GET /api/v1/nodes/{id}/terminal", s.connect)
	api.HandleFunc("/api/v1/settings/passkey", func(w http.ResponseWriter, r *http.Request) {
		s.passkey(w, r, current(r), true)
	})
	api.HandleFunc("GET /api/v1/settings", s.getSettings)
	api.HandleFunc("PUT /api/v1/settings", s.putSettings)
	api.HandleFunc("PUT /api/v1/settings/cdn", s.putAssetSettings)
	api.HandleFunc("POST /api/v1/releases/sync", s.syncRelease)
	api.HandleFunc("GET /api/v1/audit", s.history)
	s.management(api)
	mux := http.NewServeMux()
	if !lan && s.cfg.APIListen == "" {
		s.registerInference(mux)
	}
	mux.Handle("/api/v1/", s.guard(api, lan))
	files := http.FileServer(http.Dir(s.cfg.WebDir))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			http.NotFound(w, r)
			return
		}
		path := r.URL.Path
		if path != "/" && path != "/mesh.svg" && (!strings.HasPrefix(path, "/assets/") || strings.HasSuffix(path, "/") || strings.Contains(path, "..")) {
			http.NotFound(w, r)
			return
		}
		if path == "/" {
			w.Header().Set("Cache-Control", "no-store")
			base := ""
			if !lan && r.URL.Query().Get("local") != "1" {
				base = s.assetSettings().EffectiveURL
			}
			if base != "" || s.cfg.APIBaseURL != "" {
				data, err := os.ReadFile(filepath.Join(s.cfg.WebDir, "index.html"))
				if err != nil {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				page := string(data)
				if base != "" {
					u, _ := url.Parse(base) // validated at configuration time
					w.Header().Set("Content-Security-Policy", consolePolicy(origin, " https://"+u.Host))
					page = strings.NewReplacer(`"./assets/favicon-32x32.png"`, `"./assets/favicon-32x32.png"`, `"./assets/`, `"`+base+`/assets/`).Replace(page)
				}
				if s.cfg.APIBaseURL != "" {
					page = strings.Replace(page, "</head>", `<meta name="mesh-api-base" content="`+html.EscapeString(s.cfg.APIBaseURL)+`"></head>`, 1)
				}
				_, _ = w.Write([]byte(page))
				return
			}
			http.ServeFile(w, r, filepath.Join(s.cfg.WebDir, "index.html"))
			return
		}
		files.ServeHTTP(w, r)
	})
	localPolicy := consolePolicy(origin, "")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if lan {
			peer, err := netip.ParseAddrPort(r.RemoteAddr)
			if err != nil || !s.cfg.LANClients.Contains(peer.Addr().Unmap()) || "http://"+r.Host != origin {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", localPolicy)
		mux.ServeHTTP(w, r)
	})
}

func consolePolicy(origin, cdn string) string {
	socket := "wss://" + strings.TrimPrefix(origin, "https://")
	if strings.HasPrefix(origin, "http://") {
		socket = "ws://" + strings.TrimPrefix(origin, "http://")
	}
	return "default-src 'none'; script-src 'self'" + cdn + "; style-src 'self' 'unsafe-inline'" + cdn + "; img-src 'self' data:" + cdn + "; font-src 'self' data:" + cdn + "; connect-src 'self' " + socket + "; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"
}

func (s *server) closeTerminals() {
	s.mu.Lock()
	s.closing = true
	for _, a := range s.terminals {
		a.cancel()
	}
	s.mu.Unlock()
	s.terminalWG.Wait()
}
func Run(ctx context.Context, cfg Config) error {
	if _, err := os.Stat(filepath.Join(cfg.WebDir, "index.html")); err != nil {
		log.Print("管理站未挂载；API 独立运行，恢复静态目录后界面自动可用")
	}
	db, err := openDB(cfg.DataDir)
	if err != nil {
		return err
	}
	defer db.Close()
	if err = bootstrapAdmin(db); err != nil {
		return err
	}
	pair, err := centerIdentity(cfg)
	if err != nil {
		return err
	}
	s := newServer(cfg, db, fingerprint(pair.Certificate[0]))
	s.pair = pair
	if err = s.maintain(); err != nil {
		return err
	}
	web, err := net.Listen("tcp", cfg.WebListen)
	if err != nil {
		return err
	}
	defer web.Close()
	link, err := net.Listen("tcp", cfg.InternalListen)
	if err != nil {
		return err
	}
	defer link.Close()
	newConsole := func(lan bool) *http.Server {
		return &http.Server{Handler: s.console(lan), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	}
	admin := newConsole(false)
	var direct *http.Server
	var directListener net.Listener
	if cfg.LANOrigin != "" {
		directListener, err = net.Listen("tcp4", cfg.LANListen)
		if err != nil {
			return err
		}
		defer directListener.Close()
		direct = newConsole(true)
	}
	internal := &http.Server{Handler: s.internal(), TLSConfig: s.tlsConfig(pair), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 25 * time.Second, MaxHeaderBytes: 16 << 10}
	var api *http.Server
	var lan net.Listener
	if cfg.APIListen != "" {
		lan, err = net.Listen("tcp", cfg.APIListen)
		if err != nil {
			return err
		}
		defer lan.Close()
		api = &http.Server{Handler: s.lanAPI(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	}
	runCtx, cancelRun := context.WithCancel(ctx)
	admin.BaseContext = func(net.Listener) context.Context { return runCtx }
	samplesDone := make(chan struct{})
	go func() {
		defer close(samplesDone)
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			if err := s.sampleNodes(runCtx, time.Now()); err != nil && runCtx.Err() == nil {
				log.Printf("节点可用率采样失败: %v", err)
			}
			select {
			case <-runCtx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	reconciled := make(chan struct{})
	go func() { defer close(reconciled); s.reconcile(runCtx) }()
	catalogDone := make(chan struct{})
	go func() {
		defer close(catalogDone)
		tick := time.NewTicker(30 * time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-tick.C:
				_, _ = s.catalog(runCtx, false, s.probeCatalog)
			}
		}
	}()
	checkinsDone := make(chan struct{})
	go func() { defer close(checkinsDone); s.checkinLoop(runCtx) }()
	defer func() { cancelRun(); <-samplesDone; <-reconciled; <-catalogDone; <-checkinsDone }()
	done := make(chan error, 4)
	if direct != nil {
		direct.BaseContext = admin.BaseContext
		go func() { done <- direct.Serve(directListener) }()
		log.Printf("内网管理就绪 %s", directListener.Addr())
	}
	if api != nil {
		api.BaseContext = admin.BaseContext
		go func() { done <- api.Serve(lan) }()
		log.Printf("内网 API 就绪 %s", lan.Addr())
	}
	go func() { done <- admin.Serve(web) }()
	go func() { done <- internal.ServeTLS(link, "", "") }()
	log.Printf("Mesh 中控就绪 管理=%s 内部=%s", web.Addr(), link.Addr())
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	running := true
	for running {
		select {
		case <-ctx.Done():
			running = false
		case err = <-done:
			running = false
		case <-ticker.C:
			s.mu.Lock()
			s.pruneLocked()
			s.mu.Unlock()
			if e := s.maintain(); e != nil {
				log.Print("业务记录维护失败")
			}
		}
	}
	cancelRun()
	stop, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s.closeTerminals()
	if direct != nil {
		err = errors.Join(err, direct.Shutdown(stop))
	}
	if api != nil {
		err = errors.Join(err, api.Shutdown(stop))
	}
	return errors.Join(err, admin.Shutdown(stop), internal.Shutdown(stop))
}
