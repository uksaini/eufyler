package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	backendfile "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	pathutil "path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Application, local server, and desktop integration.

//go:embed web/*
var web embed.FS

type ExportJob struct {
	ID       string  `json:"id"`
	Status   string  `json:"status"`
	Progress float64 `json:"progress"`
	Filename string  `json:"filename"`
	Error    string  `json:"error,omitempty"`
	Duration int64   `json:"duration,omitempty"`
	Path     string  `json:"-"`
	cancel   context.CancelFunc
}
type App struct {
	mu                 sync.Mutex
	library            *Library
	phase, errorText   string
	scanCount          int
	scanName           string
	scanProgress       ScanProgress
	scanCancel         context.CancelFunc
	jobs               map[string]*ExportJob
	cache, token, host string
	ctx                context.Context
	shutdown           func()
}

func randomID() string {
	b := make([]byte, 24)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func respond(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	respond(w, map[string]string{"error": err.Error()})
}
func body(r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(v)
}
func (a *App) getLibrary() (*Library, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.library == nil {
		return nil, fmt.Errorf("Choose and scan an SD-card folder first.")
	}
	return a.library, nil
}
func (a *App) unlocked() (*Library, error) {
	l, e := a.getLibrary()
	if e != nil {
		return nil, e
	}
	l.mu.RLock()
	ready := l.Unlocked
	l.mu.RUnlock()
	if !ready {
		return nil, fmt.Errorf("Unlock the recordings first.")
	}
	return l, nil
}

func (a *App) startScan(path string) error {
	var err error
	path, err = directoryPath(path)
	if err != nil {
		return err
	}
	a.mu.Lock()
	if a.phase == "scanning" || a.phase == "unlocking" {
		a.mu.Unlock()
		return fmt.Errorf("Please wait for the current step to finish.")
	}
	for _, j := range a.jobs {
		if j.Status == "running" {
			a.mu.Unlock()
			return fmt.Errorf("Finish or cancel the current export before changing cards.")
		}
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.scanCancel = cancel
	a.phase = "scanning"
	a.errorText = ""
	a.scanCount = 0
	a.scanName = ""
	a.scanProgress = ScanProgress{}
	a.library = nil
	a.mu.Unlock()
	go func() {
		lib, e := scanLibrary(ctx, path, func(p ScanProgress) {
			a.mu.Lock()
			a.scanCount = p.Count
			a.scanName = p.Name
			a.scanProgress = p
			a.mu.Unlock()
		})
		a.mu.Lock()
		defer a.mu.Unlock()
		if e != nil {
			a.phase = "choose"
			a.errorText = e.Error()
			return
		}
		a.library = lib
		a.phase = "locked"
	}()
	return nil
}

func openBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.library != nil {
			a.library.mu.RLock()
			defer a.library.mu.RUnlock()
		}
		respond(w, map[string]any{"phase": a.phase, "error": a.errorText, "scanCount": a.scanCount, "scanName": a.scanName, "scan": a.scanProgress, "library": a.library, "platform": runtime.GOOS})
	})
	deviceSlots := make(chan struct{}, 1)
	mux.HandleFunc("POST /api/open-card", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Device string `json:"device"`
		}
		if err := body(r, &v); err != nil {
			fail(w, err)
			return
		}
		select {
		case deviceSlots <- struct{}{}:
			defer func() { <-deviceSlots }()
		default:
			fail(w, fmt.Errorf("Finish the current card authorization first."))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		card, err := openExtCard(ctx, v.Device)
		if err != nil {
			fail(w, err)
			return
		}
		respond(w, map[string]string{"path": "card:" + card.id + "/", "name": card.name})
	})
	mux.HandleFunc("GET /api/locations", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		respond(w, discoverLocations(ctx))
	})
	mux.HandleFunc("GET /api/browse", func(w http.ResponseWriter, r *http.Request) {
		result, err := browseDirectory(r.URL.Query().Get("path"))
		if err != nil {
			fail(w, err)
			return
		}
		respond(w, result)
	})
	probeSlots := make(chan struct{}, 2)
	mux.HandleFunc("GET /api/probe", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		select {
		case probeSlots <- struct{}{}:
			defer func() { <-probeSlots }()
		case <-ctx.Done():
			respond(w, FolderProbe{Status: "unknown", Message: "Quick check timed out. You can still verify this folder.", Limited: true})
			return
		}
		respond(w, probeFolder(ctx, r.URL.Query().Get("path")))
	})
	mux.HandleFunc("POST /api/scan", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Path string `json:"path"`
		}
		if e := body(r, &v); e != nil {
			fail(w, e)
			return
		}
		if e := a.startScan(v.Path); e != nil {
			fail(w, e)
			return
		}
		respond(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/unlock", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Serial string `json:"serial"`
		}
		if e := body(r, &v); e != nil {
			fail(w, e)
			return
		}
		l, e := a.getLibrary()
		if e != nil {
			fail(w, e)
			return
		}
		a.mu.Lock()
		if a.phase != "locked" {
			a.mu.Unlock()
			fail(w, fmt.Errorf("Please wait for the current step to finish."))
			return
		}
		a.phase = "unlocking"
		a.errorText = ""
		a.mu.Unlock()
		go func() {
			err := l.unlock(v.Serial)
			a.mu.Lock()
			defer a.mu.Unlock()
			if err != nil {
				a.phase = "locked"
				a.errorText = err.Error()
			} else {
				a.phase = "ready"
			}
		}()
		respond(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/playback", func(w http.ResponseWriter, r *http.Request) {
		l, e := a.unlocked()
		if e != nil {
			fail(w, e)
			return
		}
		at, e := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64)
		if e != nil {
			fail(w, e)
			return
		}
		p, e := l.playback(at)
		if e != nil {
			fail(w, e)
			return
		}
		respond(w, p)
	})
	mux.HandleFunc("GET /api/segment", func(w http.ResponseWriter, r *http.Request) {
		l, e := a.unlocked()
		if e != nil {
			fail(w, e)
			return
		}
		rec, e1 := strconv.Atoi(r.URL.Query().Get("record"))
		point, e2 := strconv.Atoi(r.URL.Query().Get("point"))
		base, e3 := strconv.ParseInt(r.URL.Query().Get("base"), 10, 64)
		if e1 != nil || e2 != nil || e3 != nil || base < 0 || base > 1000000000000 {
			fail(w, fmt.Errorf("invalid segment request"))
			return
		}
		data, e := l.fragment(rec, point, base)
		if e != nil {
			fail(w, e)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "private, max-age=60")
		w.Write(data)
	})
	mux.HandleFunc("POST /api/export/plan", func(w http.ResponseWriter, r *http.Request) {
		l, e := a.unlocked()
		if e != nil {
			fail(w, e)
			return
		}
		var v struct{ Start, End int64 }
		if e = body(r, &v); e != nil {
			fail(w, e)
			return
		}
		p, e := l.plan(v.Start, v.End)
		if e != nil {
			fail(w, e)
			return
		}
		respond(w, p)
	})
	mux.HandleFunc("POST /api/export", func(w http.ResponseWriter, r *http.Request) {
		l, e := a.unlocked()
		if e != nil {
			fail(w, e)
			return
		}
		var v struct{ Start, End int64 }
		if e = body(r, &v); e != nil {
			fail(w, e)
			return
		}
		p, e := l.plan(v.Start, v.End)
		if e != nil {
			fail(w, e)
			return
		}
		a.mu.Lock()
		for _, job := range a.jobs {
			if job.Status == "running" {
				a.mu.Unlock()
				fail(w, fmt.Errorf("An export is already running."))
				return
			}
		}
		id := randomID()
		ctx, cancel := context.WithCancel(a.ctx)
		name := "Eufyler_" + time.UnixMilli(v.Start).UTC().Format("2006-01-02_15-04-05") + ".mp4"
		job := &ExportJob{ID: id, Status: "running", Filename: name, Path: filepath.Join(a.cache, id+".mp4"), cancel: cancel}
		a.jobs[id] = job
		snapshot := *job
		a.mu.Unlock()
		go func() {
			duration, err := l.export(ctx, p, job.Path, func(progress float64) { a.mu.Lock(); job.Progress = progress; a.mu.Unlock() })
			a.mu.Lock()
			defer a.mu.Unlock()
			if errors.Is(err, context.Canceled) {
				job.Status = "cancelled"
			} else if err != nil {
				job.Status = "error"
				job.Error = err.Error()
			} else {
				job.Status = "complete"
				job.Duration = duration
			}
		}()
		respond(w, snapshot)
	})
	mux.HandleFunc("GET /api/export/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		j := a.jobs[r.PathValue("id")]
		if j == nil {
			http.NotFound(w, r)
			return
		}
		respond(w, j)
	})
	mux.HandleFunc("POST /api/export/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		j := a.jobs[r.PathValue("id")]
		if j == nil {
			http.NotFound(w, r)
			return
		}
		j.cancel()
		respond(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/export/{id}/download", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		j := a.jobs[r.PathValue("id")]
		if j == nil || j.Status != "complete" {
			a.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		path, name := j.Path, j.Filename
		a.mu.Unlock()
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		http.ServeFile(w, r, path)
	})
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true})
		go func() { time.Sleep(150 * time.Millisecond); a.shutdown() }()
	})
	files, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServer(http.FS(files)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", `default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; media-src 'self' blob:; connect-src 'self'; font-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'`)
		if r.Host != a.host {
			http.Error(w, "Invalid host", 403)
			return
		}
		if r.URL.Path == "/" && r.URL.Query().Get("token") != "" {
			if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("token")), []byte(a.token)) != 1 {
				http.Error(w, "Invalid session", 403)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "eufyler_session", Value: a.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		cookie, e := r.Cookie("eufyler_session")
		if e != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(a.token)) != 1 {
			http.Error(w, "Open Eufyler using the link printed by the app launcher.", 403)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+a.host {
			http.Error(w, "Invalid origin", 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func main() {
	defer closeCards()
	noOpen := flag.Bool("no-open", false, "Print the local address without opening a browser")
	source := flag.String("dir", "", "Preselect an SD-card folder")
	port := flag.Int("port", 0, "Local port (default: choose an available port)")
	flag.Parse()
	cache, e := os.MkdirTemp("", "eufyler-")
	if e != nil {
		log.Fatal(e)
	}
	defer os.RemoveAll(cache)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	listener, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if e != nil {
		log.Fatal(e)
	}
	a := &App{phase: "choose", jobs: map[string]*ExportJob{}, cache: cache, token: randomID(), host: listener.Addr().String(), ctx: ctx, shutdown: cancel}
	server := &http.Server{Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 16 * 1024, IdleTimeout: 120 * time.Second}
	url := "http://" + a.host + "/?token=" + a.token
	fmt.Printf("\n  Eufyler — local SD card viewer\n\n  %s\n\n  Fully local.\n  Quit from the app menu, or press Ctrl+C here.\n\n", url)
	if *source != "" {
		if e = a.startScan(*source); e != nil {
			log.Print(e)
		}
	}
	go func() {
		<-ctx.Done()
		a.mu.Lock()
		for _, j := range a.jobs {
			j.cancel()
		}
		if a.scanCancel != nil {
			a.scanCancel()
		}
		a.mu.Unlock()
		shutdownCtx, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		server.Shutdown(shutdownCtx)
	}()
	if !*noOpen {
		go func() {
			time.Sleep(200 * time.Millisecond)
			if e := openBrowser(url); e != nil {
				log.Printf("Open the address above in your browser: %v", e)
			}
		}()
	}
	if e = server.Serve(listener); e != nil && !errors.Is(e, http.ErrServerClosed) {
		log.Print(e)
	}
}

// Read-only ext4 sources. Device descriptors remain private to this process.
// All mutations still use ordinary output files; source handles expose no Write.
type sourceFile interface {
	io.Reader
	io.ReaderAt
	io.Closer
	Stat() (os.FileInfo, error)
	ReadDir(int) ([]os.DirEntry, error)
}
type extCard struct {
	id, name, device string
	deviceFile       *os.File
	filesystem       *ext4.FileSystem
	mu               sync.Mutex
}

var cardRegistry = struct {
	sync.Mutex
	cards map[string]*extCard
}{cards: map[string]*extCard{}}
var cardDevicePattern = regexp.MustCompile(`^/dev/disk[0-9]+s[0-9]+$`)

// Restrict every library read to the selected partition and withhold all write
// interfaces, even though the underlying filesystem package also supports writes.
type boundedCard struct {
	*os.File
	limit int64
}

func (f *boundedCard) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off > f.limit || int64(len(p)) > f.limit-off {
		return 0, io.ErrUnexpectedEOF
	}
	return f.File.ReadAt(p, off)
}
func newExtCard(file *os.File, size int64, name, device string) (*extCard, error) {
	var header [2048]byte
	if _, err := file.ReadAt(header[:], 0); err != nil {
		return nil, fmt.Errorf("Could not read the card. Check the connection: %w", err)
	}
	if binary.LittleEndian.Uint16(header[1080:1082]) != 0xef53 {
		return nil, fmt.Errorf("This card does not contain a supported ext4 filesystem.")
	}
	if binary.LittleEndian.Uint32(header[1120:1124])&4 != 0 {
		return nil, fmt.Errorf("This filesystem needs journal recovery. Eufyler will not modify it; shut down the camera cleanly and try again.")
	}
	reader, err := ext4.Read(backendfile.New(&boundedCard{file, size}, true), size, 0, 512)
	if err != nil {
		return nil, fmt.Errorf("This ext4 filesystem could not be read: %w", err)
	}
	if _, err = reader.ReadDir("."); err != nil {
		return nil, fmt.Errorf("The card directory could not be read: %w", err)
	}
	return &extCard{id: randomID(), name: name, device: device, deviceFile: file, filesystem: reader}, nil
}
func openExtCard(ctx context.Context, device string) (*extCard, error) {
	if runtime.GOOS != "darwin" || !cardDevicePattern.MatchString(device) {
		return nil, fmt.Errorf("Choose a detected Linux SD-card partition.")
	}
	data, err := systemOutputTimeout(ctx, 15*time.Second, "diskutil", "info", "-plist", device)
	if err != nil {
		return nil, fmt.Errorf("The card is no longer available. Refresh connected drives.")
	}
	info, err := decodePlist(data)
	if err != nil {
		return nil, err
	}
	size, _ := info["Size"].(int64)
	if !boolValue(info, "RemovableMedia") || boolValue(info, "OSInternalMedia") || boolValue(info, "WholeDisk") || textValue(info, "Content") != "Linux" || textValue(info, "MountPoint") != "" || size < 2048 {
		return nil, fmt.Errorf("Direct access is limited to unmounted, removable Linux-card partitions.")
	}
	file, err := openReadOnlyDevice(ctx, device)
	if err != nil {
		return nil, err
	}
	card, err := newExtCard(file, size, "SD card", device)
	if err != nil {
		file.Close()
		return nil, err
	}
	if ctx.Err() != nil {
		file.Close()
		return nil, ctx.Err()
	}
	cardRegistry.Lock()
	defer cardRegistry.Unlock()
	if len(cardRegistry.cards) >= 8 {
		file.Close()
		return nil, fmt.Errorf("Close and reopen Eufyler before opening more cards.")
	}
	cardRegistry.cards[card.id] = card
	return card, nil
}
func closeCards() {
	cardRegistry.Lock()
	defer cardRegistry.Unlock()
	for id, card := range cardRegistry.cards {
		card.deviceFile.Close()
		delete(cardRegistry.cards, id)
	}
}
func resolveCardPath(name string) (*extCard, string, error) {
	path := strings.ReplaceAll(name, `\`, "/")
	parts := strings.SplitN(strings.TrimPrefix(path, "card:"), "/", 2)
	cardRegistry.Lock()
	card := cardRegistry.cards[parts[0]]
	cardRegistry.Unlock()
	if card == nil {
		return nil, "", fmt.Errorf("This card session has ended. Open the card again.")
	}
	relative := "."
	if len(parts) == 2 {
		relative = pathutil.Clean(parts[1])
		if relative == "" {
			relative = "."
		}
	}
	if !fs.ValidPath(relative) || strings.Contains(relative, "\x00") {
		return nil, "", fmt.Errorf("Invalid card folder path.")
	}
	return card, relative, nil
}
func sourceParent(name string) string {
	if strings.HasPrefix(name, "card:") {
		card, relative, err := resolveCardPath(name)
		if err != nil {
			return name
		}
		if relative == "." {
			return name
		}
		parent := pathutil.Dir(relative)
		if parent == "." {
			parent = ""
		}
		return "card:" + card.id + "/" + parent
	}
	return filepath.Dir(name)
}
func (c *extCard) stat(relative string) (os.FileInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if relative == "." {
		relative = "/"
	}
	return c.filesystem.Stat(relative)
}

type cardFile struct {
	card     *extCard
	relative string
	info     os.FileInfo
	file     interface {
		io.Reader
		io.Seeker
		io.Closer
	}
	entries        []os.DirEntry
	position       int
	listed, closed bool
	mu             sync.Mutex
}

func openSource(name string) (sourceFile, error) {
	if !strings.HasPrefix(name, "card:") {
		return os.Open(name)
	}
	card, relative, err := resolveCardPath(name)
	if err != nil {
		return nil, err
	}
	info, err := card.stat(relative)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("Symbolic links on cards are not followed.")
	}
	result := &cardFile{card: card, relative: relative, info: info}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("Not a regular recording file.")
		}
		card.mu.Lock()
		result.file, err = card.filesystem.OpenFile(relative, os.O_RDONLY)
		card.mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}
func (f *cardFile) Stat() (os.FileInfo, error) { return f.info, nil }
func (f *cardFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	if f.file != nil {
		return f.file.Close()
	}
	return nil
}
func (f *cardFile) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || f.file == nil {
		return 0, os.ErrInvalid
	}
	return f.file.Read(p)
}
func (f *cardFile) ReadAt(p []byte, off int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || f.file == nil || off < 0 {
		return 0, os.ErrInvalid
	}
	old, err := f.file.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if _, err = f.file.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := io.ReadFull(f.file, p)
	_, restoreErr := f.file.Seek(old, io.SeekStart)
	if err == io.ErrUnexpectedEOF {
		err = io.EOF
	}
	if err == nil {
		err = restoreErr
	}
	return n, err
}
func (f *cardFile) ReadDir(n int) ([]os.DirEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || !f.info.IsDir() {
		return nil, os.ErrInvalid
	}
	if !f.listed {
		f.card.mu.Lock()
		entries, err := f.card.filesystem.ReadDir(f.relative)
		f.card.mu.Unlock()
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.Name() != "." && entry.Name() != ".." && fs.ValidPath(entry.Name()) && !strings.ContainsAny(entry.Name(), `/\`) {
				f.entries = append(f.entries, entry)
			}
		}
		f.listed = true
	}
	if f.position >= len(f.entries) {
		if n > 0 {
			return nil, io.EOF
		}
		return []os.DirEntry{}, nil
	}
	end := len(f.entries)
	if n > 0 {
		end = min(end, f.position+n)
	}
	result := f.entries[f.position:end]
	f.position = end
	return result, nil
}
func walkSource(root string, visit fs.WalkDirFunc) error {
	if !strings.HasPrefix(root, "card:") {
		return filepath.WalkDir(root, visit)
	}
	var walk func(string, int) error
	walk = func(name string, depth int) error {
		if depth > 64 {
			return fmt.Errorf("Card directory nesting is too deep.")
		}
		f, err := openSource(name)
		if err != nil {
			return visit(name, nil, err)
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return visit(name, nil, err)
		}
		entry := fs.FileInfoToDirEntry(info)
		if err = visit(name, entry, nil); err != nil {
			f.Close()
			if err == fs.SkipDir {
				return nil
			}
			return err
		}
		if !entry.IsDir() {
			f.Close()
			return nil
		}
		entries, err := f.ReadDir(-1)
		f.Close()
		if err != nil {
			return visit(name, entry, err)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, child := range entries {
			if child.Type()&os.ModeSymlink != 0 {
				continue
			}
			if err = walk(filepath.Join(name, child.Name()), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(root, 0)
}

// Local drive discovery and the in-app folder browser.

type Location struct {
	CanRead   bool   `json:"canRead,omitempty"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	Device    string `json:"device,omitempty"`
	Format    string `json:"format,omitempty"`
	Bytes     int64  `json:"bytes,omitempty"`
	Available bool   `json:"available"`
	AutoCheck bool   `json:"autoCheck"`
}
type Locations struct {
	Items    []Location `json:"items"`
	Warnings []string   `json:"warnings"`
}
type BrowserEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Directory bool   `json:"directory"`
	Bytes     int64  `json:"bytes"`
}
type DirectoryListing struct {
	DisplayPath string         `json:"displayPath,omitempty"`
	SourceRoot  string         `json:"sourceRoot,omitempty"`
	Path        string         `json:"path"`
	Parent      string         `json:"parent"`
	Entries     []BrowserEntry `json:"entries"`
	Truncated   bool           `json:"truncated"`
}
type FolderProbe struct {
	Status      string `json:"status"`
	Message     string `json:"message"`
	Supported   int    `json:"supported"`
	Unsupported int    `json:"unsupported"`
	Checked     int    `json:"checked"`
	Limited     bool   `json:"limited"`
}

func directoryPath(path string) (string, error) {
	if strings.HasPrefix(path, "card:") {
		card, relative, err := resolveCardPath(path)
		if err != nil {
			return "", err
		}
		stat, err := card.stat(relative)
		if err != nil || !stat.IsDir() {
			return "", fmt.Errorf("This card folder is unavailable. Reconnect the card and open it again.")
		}
		if relative == "." {
			relative = ""
		}
		return "card:" + card.id + "/" + relative, nil
	}
	if path == "" {
		return "", fmt.Errorf("Choose a folder or enter its full path.")
	}
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("The home folder could not be found.")
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, path[2:])
		}
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("This folder path is not valid.")
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("This folder is no longer available. Check that the drive is connected.")
		}
		return "", fmt.Errorf("This folder could not be opened. Check its access permissions.")
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("This folder could not be read. Check its access permissions.")
	}
	if !st.IsDir() {
		return "", fmt.Errorf("Choose a folder containing recordings. Devices and individual files cannot be opened here.")
	}
	return path, nil
}

func browseDirectory(path string) (DirectoryListing, error) {
	path, err := directoryPath(path)
	result := DirectoryListing{Path: path, Entries: []BrowserEntry{}}
	if strings.HasPrefix(path, "card:") {
		if card, rel, e := resolveCardPath(path); e == nil {
			if rel == "." {
				rel = ""
			}
			result.DisplayPath = card.name + ":/" + rel
			result.SourceRoot = "card:" + card.id + "/"
		}
	}
	if err != nil {
		return result, err
	}
	f, err := openSource(path)
	if err != nil {
		return result, fmt.Errorf("This folder could not be read. Check its access permissions.")
	}
	defer f.Close()
	entries, err := f.ReadDir(1001)
	if err != nil && err != io.EOF {
		return result, fmt.Errorf("This folder could not be read. Check that the drive is connected.")
	}
	if len(entries) > 1000 {
		entries = entries[:1000]
		result.Truncated = true
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		st, err := entry.Info()
		if err != nil || !(st.IsDir() || st.Mode().IsRegular()) {
			continue
		}
		result.Entries = append(result.Entries, BrowserEntry{entry.Name(), filepath.Join(path, entry.Name()), st.IsDir(), st.Size()})
	}
	sort.Slice(result.Entries, func(i, j int) bool {
		a, b := result.Entries[i], result.Entries[j]
		if a.Directory != b.Directory {
			return a.Directory
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	if parent := sourceParent(path); parent != path {
		result.Parent = parent
	}
	return result, nil
}

// Quick checks read only headers, have bounded work, and never follow symlinks.
// A match is provisional; the selected folder still receives a full verification.
func probeFolder(ctx context.Context, path string) FolderProbe {
	result := FolderProbe{Status: "unknown", Message: "No recording headers found in this quick check."}
	path, err := directoryPath(path)
	if err != nil {
		result.Status = "unreadable"
		result.Message = err.Error()
		return result
	}
	type folder struct {
		path  string
		depth int
	}
	queue := []folder{{path, 0}}
	visited := 0
	denied := 0
	for len(queue) > 0 && visited < 3000 && result.Checked < 48 && result.Supported < 4 {
		if ctx.Err() != nil {
			result.Limited = true
			break
		}
		current := queue[0]
		queue = queue[1:]
		f, err := openSource(current.path)
		if err != nil {
			denied++
			continue
		}
		entries, readErr := f.ReadDir(501)
		f.Close()
		if readErr != nil && readErr != io.EOF {
			denied++
			continue
		}
		if len(entries) > 500 {
			entries = entries[:500]
			result.Limited = true
		}
		sort.SliceStable(entries, func(i, j int) bool { return probePriority(entries[i].Name()) < probePriority(entries[j].Name()) })
		for _, entry := range entries {
			if ctx.Err() != nil || visited >= 3000 || result.Checked >= 48 || result.Supported >= 4 {
				result.Limited = true
				break
			}
			visited++
			if strings.HasPrefix(entry.Name(), ".") || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			next := filepath.Join(current.path, entry.Name())
			if entry.IsDir() {
				switch strings.ToLower(entry.Name()) {
				case "node_modules", "recovery", "applications", "library", "system", "windows", "program files", "$recycle.bin":
					continue
				}
				if current.depth < 8 {
					queue = append(queue, folder{next, current.depth + 1})
				} else {
					result.Limited = true
				}
				continue
			}
			candidate, _ := recordingCandidate(next, entry.Name())
			ext := strings.ToLower(filepath.Ext(entry.Name()))
			if !candidate && ext != ".zxvideo" && ext != ".dat" {
				continue
			}
			st, err := entry.Info()
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			file, err := openSource(next)
			if err != nil {
				denied++
				continue
			}
			result.Checked++
			first, err := firstSourceFrame(file, st.Size())
			if err == nil && first.Kind == 2 && first.Key && candidate {
				result.Supported++
			} else {
				var signature [4]byte
				if _, err := file.ReadAt(signature[:], 0); err == nil && string(signature[:]) == "XZYH" {
					result.Unsupported++
				}
			}
			file.Close()
		}
	}
	result.Limited = result.Limited || len(queue) > 0 || denied > 0
	switch {
	case result.Supported > 0:
		result.Status = "found"
		result.Message = "Recording headers found. Ready for full verification."
	case result.Unsupported > 0:
		result.Status = "unsupported"
		result.Message = "Camera files found, but their recording format is not supported yet."
	case denied > 0 && result.Checked == 0:
		result.Status = "unreadable"
		result.Message = "Some folders could not be read. Check access permissions or browse to a recordings folder."
	}
	return result
}
func probePriority(name string) int {
	name = strings.ToLower(name)
	if name == "record" || name == "alldayrecord" || name == "event" || name == "events" || name == "eventrecord" || strings.HasPrefix(name, "camera") {
		return 0
	}
	if len(name) > 0 && name[0] >= '0' && name[0] <= '9' {
		return 1
	}
	return 2
}
func recordingCandidate(path, name string) (bool, bool) {
	name = strings.TrimSuffix(name, ".tmp")
	_, err := strconv.ParseInt(name, 10, 64)
	inEvents := eventFolder(path)
	ext := strings.ToLower(filepath.Ext(name))
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	_, stampErr := strconv.ParseUint(stem, 10, 64)
	xzyhName := len(stem) == 14 && stampErr == nil && (ext == ".dat" || ext == ".zxvideo")
	return xzyhName || len(name) == 13 && err == nil || inEvents && (ext == ".zxvideo" || ext == ".dat" || ext == ".mp4" || ext == ".video" || err == nil), inEvents
}

func systemOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	return systemOutputTimeout(ctx, 3*time.Second, name, args...)
}
func systemOutputTimeout(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 300 * time.Millisecond
	quietCommand(cmd)
	return cmd.Output()
}

// Apple's disk inventory is a plist. Decode only its scalar, array, and dictionary
// values; no external parser, mount operation, or raw-device read is required.
func plistValue(decoder *xml.Decoder, start xml.StartElement) (any, error) {
	switch start.Name.Local {
	case "string", "key", "integer":
		var value string
		err := decoder.DecodeElement(&value, &start)
		if start.Name.Local == "integer" {
			n, e := strconv.ParseInt(value, 10, 64)
			if err == nil {
				err = e
			}
			return n, err
		}
		return value, err
	case "true", "false":
		err := decoder.Skip()
		return start.Name.Local == "true", err
	}
	values := []any{}
	for {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		if end, ok := token.(xml.EndElement); ok && end.Name == start.Name {
			break
		}
		if child, ok := token.(xml.StartElement); ok {
			value, err := plistValue(decoder, child)
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
	}
	if start.Name.Local == "dict" {
		if len(values)%2 != 0 {
			return nil, fmt.Errorf("Invalid disk metadata")
		}
		result := map[string]any{}
		for i := 0; i < len(values); i += 2 {
			key, ok := values[i].(string)
			if !ok {
				return nil, fmt.Errorf("Invalid disk metadata")
			}
			result[key] = values[i+1]
		}
		return result, nil
	}
	if start.Name.Local == "plist" && len(values) == 1 {
		return values[0], nil
	}
	return values, nil
}
func decodePlist(data []byte) (map[string]any, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		if start, ok := token.(xml.StartElement); ok {
			value, err := plistValue(decoder, start)
			result, ok := value.(map[string]any)
			if !ok && err == nil {
				err = fmt.Errorf("Invalid disk metadata")
			}
			return result, err
		}
	}
}
func textValue(m map[string]any, key string) string { value, _ := m[key].(string); return value }
func boolValue(m map[string]any, key string) bool   { value, _ := m[key].(bool); return value }
func macCardLocations(ctx context.Context, query func(context.Context, string, ...string) ([]byte, error)) ([]Location, error) {
	data, err := query(ctx, "diskutil", "list", "-plist", "physical")
	if err != nil {
		return nil, err
	}
	inventory, err := decodePlist(data)
	if err != nil {
		return nil, err
	}
	disks, _ := inventory["AllDisksAndPartitions"].([]any)
	result := []Location{}
	for _, item := range disks {
		disk, ok := item.(map[string]any)
		if !ok {
			continue
		}
		device := textValue(disk, "DeviceIdentifier")
		if device == "" {
			continue
		}
		data, err := query(ctx, "diskutil", "info", "-plist", device)
		if err != nil {
			continue
		}
		info, err := decodePlist(data)
		if err != nil {
			continue
		}
		if !boolValue(info, "Ejectable") && !boolValue(info, "RemovableMedia") && boolValue(info, "Internal") {
			continue
		}
		parts, _ := disk["Partitions"].([]any)
		if len(parts) == 0 {
			parts = []any{disk}
		}
		for _, item := range parts {
			part, ok := item.(map[string]any)
			if !ok {
				continue
			}
			format := textValue(part, "Content")
			if format == "EFI" || strings.HasPrefix(format, "Apple_APFS") {
				continue
			}
			device := textValue(part, "DeviceIdentifier")
			path := textValue(part, "MountPoint")
			name := textValue(part, "VolumeName")
			if name == "" {
				name = "SD card / drive"
			}
			size, _ := part["Size"].(int64)
			result = append(result, Location{Name: name, Path: path, Kind: "drive", Device: "/dev/" + device, Format: format, Bytes: size, Available: path != "", AutoCheck: path != ""})
		}
	}
	return result, nil
}

func linuxMounts(data []byte) []Location {
	result := []Location{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for scanner.Scan() {
		halves := strings.SplitN(scanner.Text(), " - ", 2)
		if len(halves) != 2 {
			continue
		}
		left, right := strings.Fields(halves[0]), strings.Fields(halves[1])
		if len(left) < 5 || len(right) < 2 {
			continue
		}
		path := unescape.Replace(left[4])
		if path == "/" || strings.HasPrefix(path, "/proc") || strings.HasPrefix(path, "/sys") || strings.HasPrefix(path, "/dev") {
			continue
		}
		switch right[0] {
		case "tmpfs", "devtmpfs", "cgroup", "cgroup2", "proc", "sysfs", "overlay", "squashfs", "autofs":
			continue
		}
		result = append(result, Location{Name: filepath.Base(path), Path: path, Kind: "drive", Device: unescape.Replace(right[1]), Format: right[0], Available: true, AutoCheck: true})
	}
	return result
}
func linuxDevices(data []byte) ([]Location, error) {
	type device struct {
		Name        string            `json:"name"`
		Path        string            `json:"path"`
		Label       string            `json:"label"`
		Format      string            `json:"fstype"`
		Size        int64             `json:"size"`
		Type        string            `json:"type"`
		Removable   json.RawMessage   `json:"rm"`
		Hotplug     json.RawMessage   `json:"hotplug"`
		Mountpoints []string          `json:"mountpoints"`
		Children    []json.RawMessage `json:"children"`
	}
	var inventory struct {
		Devices []json.RawMessage `json:"blockdevices"`
	}
	if err := json.Unmarshal(data, &inventory); err != nil {
		return nil, err
	}
	result := []Location{}
	var visit func(json.RawMessage, bool)
	visit = func(raw json.RawMessage, removable bool) {
		var d device
		if json.Unmarshal(raw, &d) != nil {
			return
		}
		removable = removable || string(d.Removable) == "true" || string(d.Removable) == "1" || string(d.Hotplug) == "true" || string(d.Hotplug) == "1"
		for _, child := range d.Children {
			visit(child, removable)
		}
		if !removable || len(d.Children) > 0 || (d.Type != "part" && d.Type != "disk") {
			return
		}
		path := ""
		for _, mount := range d.Mountpoints {
			if mount != "" {
				path = mount
				break
			}
		}
		name := d.Label
		if name == "" {
			name = "SD card / drive"
		}
		result = append(result, Location{Name: name, Path: path, Kind: "drive", Device: d.Path, Format: d.Format, Bytes: d.Size, Available: path != "", AutoCheck: path != ""})
	}
	for _, d := range inventory.Devices {
		visit(d, false)
	}
	return result, nil
}
func windowsLocations(data []byte) ([]Location, error) {
	var inventory struct {
		Volumes []struct {
			DeviceID, VolumeName, FileSystem string
			Size                             *uint64
			DriveType                        int
		} `json:"volumes"`
		Partitions []struct {
			DiskNumber, PartitionNumber int
			Size                        uint64
		} `json:"partitions"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), &inventory); err != nil {
		return nil, err
	}
	result := []Location{}
	for _, v := range inventory.Volumes {
		name := v.VolumeName
		if name == "" {
			name = v.DeviceID
		}
		size := int64(0)
		if v.Size != nil {
			size = int64(*v.Size)
		}
		available := v.FileSystem != "" || v.DriveType == 4
		path := v.DeviceID + `\`
		if !available {
			path = ""
		}
		result = append(result, Location{Name: name, Path: path, Kind: "drive", Device: v.DeviceID, Format: v.FileSystem, Bytes: size, Available: available, AutoCheck: available && !strings.EqualFold(v.DeviceID, os.Getenv("SystemDrive"))})
	}
	for _, p := range inventory.Partitions {
		result = append(result, Location{Name: "Unmounted partition", Kind: "drive", Device: fmt.Sprintf("Disk %d · Partition %d", p.DiskNumber, p.PartitionNumber), Bytes: int64(p.Size)})
	}
	return result, nil
}
func discoverLocations(ctx context.Context) Locations {
	result := Locations{Items: []Location{}, Warnings: []string{}}
	seen := map[string]int{}
	add := func(location Location) {
		key := location.Path
		if key == "" {
			key = location.Device
		}
		if key == "" {
			return
		}
		if i, ok := seen[key]; ok {
			if location.Device != "" {
				result.Items[i] = location
			}
			return
		}
		seen[key] = len(result.Items)
		result.Items = append(result.Items, location)
	}
	switch runtime.GOOS {
	case "darwin":
		if entries, err := os.ReadDir("/Volumes"); err == nil {
			for _, entry := range entries {
				if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
					add(Location{Name: entry.Name(), Path: filepath.Join("/Volumes", entry.Name()), Kind: "drive", Available: true, AutoCheck: true})
				}
			}
		}
		cards, err := macCardLocations(ctx, systemOutput)
		if err != nil {
			result.Warnings = append(result.Warnings, "Some device details are unavailable. Mounted folders are still listed.")
		}
		for _, location := range cards {
			add(location)
		}
	case "windows":
		script := `[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new(); $volumes = @(Get-CimInstance Win32_LogicalDisk | Select-Object DeviceID,VolumeName,FileSystem,Size,DriveType); $parts = @(Get-Partition -ErrorAction SilentlyContinue | Where-Object { -not $_.DriveLetter -and -not $_.IsSystem -and -not $_.IsBoot -and $_.Type -ne 'Reserved' -and -not $_.AccessPaths } | Select-Object DiskNumber,PartitionNumber,Size); @{volumes=$volumes;partitions=$parts} | ConvertTo-Json -Depth 4 -Compress`
		data, err := systemOutput(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
		if err == nil {
			var locations []Location
			locations, err = windowsLocations(data)
			for _, location := range locations {
				add(location)
			}
		}
		if err != nil {
			result.Warnings = append(result.Warnings, "Drive details are unavailable. Showing accessible drive letters.")
			for drive := 'A'; drive <= 'Z'; drive++ {
				path := string(drive) + `:\`
				if st, e := os.Stat(path); e == nil && st.IsDir() {
					add(Location{Name: string(drive) + ":", Path: path, Kind: "drive", Available: true})
				}
			}
		}
	default:
		if data, err := os.ReadFile("/proc/self/mountinfo"); err == nil {
			for _, location := range linuxMounts(data) {
				add(location)
			}
		}
		data, err := systemOutput(ctx, "lsblk", "--json", "--bytes", "--output", "NAME,PATH,LABEL,FSTYPE,SIZE,TYPE,RM,HOTPLUG,MOUNTPOINTS")
		if err == nil {
			var locations []Location
			locations, err = linuxDevices(data)
			for _, location := range locations {
				add(location)
			}
		}
		if err != nil {
			result.Warnings = append(result.Warnings, "Unmounted device details are unavailable. Mounted folders are still listed.")
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, item := range []struct{ name, path string }{{"Home", home}, {"Desktop", filepath.Join(home, "Desktop")}, {"Downloads", filepath.Join(home, "Downloads")}} {
			if st, e := os.Stat(item.path); e == nil && st.IsDir() {
				add(Location{Name: item.name, Path: item.path, Kind: "folder", Available: true})
			}
		}
	}
	if runtime.GOOS != "windows" {
		add(Location{Name: "Computer", Path: "/", Kind: "folder", Available: true})
	}
	for i := range result.Items {
		location := &result.Items[i]
		location.CanRead = runtime.GOOS == "darwin" && !location.Available && location.Format == "Linux"
		cardRegistry.Lock()
		for _, card := range cardRegistry.cards {
			if card.device != location.Device {
				continue
			}
			var signature [2]byte
			if _, err := card.deviceFile.ReadAt(signature[:], 1080); err == nil && signature == [2]byte{0x53, 0xef} {
				location.Path = "card:" + card.id + "/"
				location.Available = true
				location.AutoCheck = true
				location.CanRead = false
				location.Format = "ext4 · read-only"
				break
			}
		}
		cardRegistry.Unlock()
	}

	return result
}

// Recording format, indexing, and library scanning.

type Frame struct {
	Offset        int64
	Length        int
	Kind          byte
	Key           bool
	PTS, Wall     int64
	Width, Height int
	Code          string
	AudioIndex    int64
	Parts         []FramePart
	Step          int64
}
type FramePart struct {
	Offset int64
	Length int
}
type SeekPoint struct {
	Wall   int64 `json:"wall"`
	Offset int64 `json:"-"`
	PTS    int64 `json:"-"`
}
type Recording struct {
	ID            int         `json:"id"`
	Name          string      `json:"name"`
	Path          string      `json:"-"`
	Start         int64       `json:"start"`
	End           int64       `json:"end"`
	Bytes         int64       `json:"bytes"`
	Partial       bool        `json:"partial"`
	Event         bool        `json:"event,omitempty"`
	Points        []SeekPoint `json:"-"`
	Code          string      `json:"-"`
	Width, Height int         `json:"-"`
	LastPTS       int64       `json:"-"`
	Format        string      `json:"-"`
	Step          int64       `json:"-"`
}
type Interval struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}
type ScanProgress struct {
	ActiveStart int64      `json:"activeStart"`
	Total       int        `json:"total"`
	Discovering bool       `json:"discovering"`
	Count       int        `json:"count"`
	Name        string     `json:"name"`
	Verified    int        `json:"verified"`
	Bytes       int64      `json:"bytes"`
	Intervals   []Interval `json:"intervals"`
}
type Event struct {
	Record int   `json:"record"`
	Start  int64 `json:"start"`
	End    int64 `json:"end"`
}
type Library struct {
	Name              string            `json:"name"`
	Root              string            `json:"-"`
	Recordings        []*Recording      `json:"recordings"`
	Intervals         []Interval        `json:"intervals"`
	Bytes             int64             `json:"bytes"`
	Warnings          []string          `json:"warnings"`
	Events            []Event           `json:"events"`
	UnsupportedEvents int               `json:"unsupportedEvents"`
	Unlocked          bool              `json:"unlocked"`
	Keys              map[string][]byte `json:"-"`
	mu                sync.RWMutex
	cacheMu           sync.Mutex
	cache             map[int]*Details
	cacheOrder        []int
}
type Details struct {
	Frames        []Frame
	AudioStart    int64
	AudioRate     int
	AudioChannels int
	ASC           []byte
}

func readHeader(f io.ReaderAt, offset, size int64) (Frame, error) {
	var r Frame
	r.Offset = offset
	if offset == size {
		return r, io.EOF
	}
	if size-offset == 8 {
		var footer [8]byte
		if _, err := f.ReadAt(footer[:], offset); err != nil {
			return r, err
		}
		stamp := binary.LittleEndian.Uint64(footer[:])
		if stamp < 1000000000000 || stamp > 4000000000000 {
			return r, fmt.Errorf("invalid recording footer")
		}
		return r, io.EOF
	}
	var h [116]byte
	if _, err := f.ReadAt(h[:], offset); err != nil {
		return r, err
	}
	le := binary.LittleEndian
	n := int(le.Uint32(h[16:20]))
	if le.Uint32(h[4:8]) != 112 || le.Uint32(h[8:12]) != 1 || int(le.Uint32(h[:4])) != 112+n || n <= 0 || n > 32*1024*1024 || (h[12] != 1 && h[12] != 2) {
		return r, fmt.Errorf("unrecognized recording header at byte %d", offset)
	}
	if offset+116+int64(n) > size {
		return r, fmt.Errorf("incomplete frame at byte %d", offset)
	}
	r.Length = n
	r.Kind = h[12]
	r.Key = h[13] != 0
	r.PTS = int64(le.Uint64(h[20:28]))
	r.Wall = int64(le.Uint64(h[28:36]))
	r.Width = int(le.Uint16(h[48:50]))
	r.Height = int(le.Uint16(h[50:52]))
	r.Code = strings.TrimRight(string(h[52:84]), "\x00")
	if r.Wall < 1000000000000 || r.Wall > 4000000000000 {
		return r, fmt.Errorf("invalid recording timestamp")
	}
	return r, nil
}

func payload(f io.ReaderAt, r Frame) ([]byte, error) {
	b := make([]byte, r.Length)
	if len(r.Parts) > 0 {
		pos := 0
		for _, part := range r.Parts {
			if _, err := f.ReadAt(b[pos:pos+part.Length], part.Offset); err != nil {
				return nil, err
			}
			pos += part.Length
		}
		return b, nil
	}
	_, err := f.ReadAt(b, r.Offset+116)
	return b, err
}

// XZYH stores timestamps in milliseconds and splits large video frames into
// separately encrypted records. Only headers are indexed; media stays on card.
func xzyhHeader(f io.ReaderAt, offset, size int64) (Frame, int64, bool, error) {
	r := Frame{Offset: offset}
	var h [38]byte
	if size-offset < 32 {
		return r, 0, false, fmt.Errorf("incomplete XZYH header")
	}
	if _, err := f.ReadAt(h[:32], offset); err != nil {
		return r, 0, false, err
	}
	le := binary.LittleEndian
	total, length := int64(le.Uint32(h[6:10]))+16, int64(le.Uint32(h[16:20]))
	head := total - length
	flags := le.Uint16(h[10:12])
	if string(h[:4]) != "XZYH" || length <= 0 || length > 32*1024*1024 || total > size-offset || (head != 32 && head != 38) || flags & ^uint16(0x103) != 0 {
		return r, 0, false, fmt.Errorf("invalid XZYH record at byte %d", offset)
	}
	if head == 38 {
		if _, err := f.ReadAt(h[32:], offset+32); err != nil {
			return r, 0, false, err
		}
	}
	r.Wall = int64(le.Uint64(h[head-8 : head]))
	r.PTS = r.Wall
	if r.Wall < 1000000000000 || r.Wall > 4000000000000 {
		return r, 0, false, fmt.Errorf("invalid XZYH timestamp")
	}
	switch {
	case h[4] == 0x14 && head == 38 && (flags&255 == 1 || flags&255 == 3):
		r.Kind = 2
		r.Key = flags&255 == 3
		r.Width, r.Height = int(le.Uint16(h[26:28])), int(le.Uint16(h[28:30]))
		fps := int64(le.Uint16(h[24:26]))
		if fps < 1 || fps > 240 || r.Width == 0 || r.Height == 0 {
			return r, 0, false, fmt.Errorf("invalid XZYH video dimensions or rate")
		}
		r.Step = (1000 + fps/2) / fps
	case h[4] == 0x15 && head == 32 && flags == 2:
		r.Kind = 1
	default:
		return r, 0, false, fmt.Errorf("unsupported XZYH stream")
	}
	r.Length = int(length)
	r.Parts = []FramePart{{offset + head, int(length)}}
	return r, total, flags&0x100 != 0, nil
}

func readXZYHFrames(f io.ReaderAt, size int64) ([]Frame, error) {
	var frames []Frame
	pending := -1
	for offset := int64(0); offset < size; {
		r, total, more, err := xzyhHeader(f, offset, size)
		if err != nil {
			return nil, err
		}
		if r.Kind == 2 && pending >= 0 {
			p := &frames[pending]
			if r.PTS != p.PTS || r.Key != p.Key || r.Width != p.Width || r.Height != p.Height || p.Length+r.Length > 32*1024*1024 {
				return nil, fmt.Errorf("incomplete or mismatched XZYH frame fragments")
			}
			p.Parts = append(p.Parts, r.Parts...)
			p.Length += r.Length
		} else {
			frames = append(frames, r)
			if r.Kind == 2 && more {
				pending = len(frames) - 1
			}
		}
		if r.Kind == 2 && !more {
			pending = -1
		}
		offset += total
		if len(frames) > 2000000 {
			return nil, fmt.Errorf("recording contains too many frames")
		}
	}
	if pending >= 0 {
		return nil, fmt.Errorf("incomplete XZYH frame fragments")
	}
	return frames, nil
}

func validMediaCode(code string) bool {
	if len(code) != 10 || !strings.HasPrefix(code, "01") {
		return false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func xzyhMetadata(path string) (string, bool) {
	stem := strings.TrimSuffix(path, filepath.Ext(path))
	code, event := "", false
	// Event sidecars are newline-delimited JSON. Never retain account, serial,
	// location, or other unrelated fields in the library or responses.
	if f, err := openSource(stem + ".txt"); err == nil {
		scanner := bufio.NewScanner(io.LimitReader(f, 1024*1024))
		for scanner.Scan() {
			var row struct {
				Table   string `json:"table"`
				Payload struct {
					Code      string `json:"ts"`
					Trigger   int    `json:"trigger_type"`
					Detection int    `json:"detection_type"`
				} `json:"payload"`
			}
			if json.Unmarshal(scanner.Bytes(), &row) != nil {
				continue
			}
			if row.Table == "history_record_info" {
				if validMediaCode(row.Payload.Code) {
					code = row.Payload.Code
				}
				event = event || row.Payload.Trigger > 0
			}
			if row.Table == "record_crop_picture_info" && row.Payload.Detection > 0 {
				event = true
			}
		}
		f.Close()
	}
	if code != "" {
		return code, event
	}
	for _, suffix := range []string{"_snapshot.jpg", ".jpg", "n.jpg", "c.jpg"} {
		f, err := openSource(stem + suffix)
		if err != nil {
			continue
		}
		var header [96]byte
		n, _ := f.ReadAt(header[:], 0)
		f.Close()
		fields := bytes.SplitN(header[:n], []byte(":"), 4)
		if len(fields) == 4 && len(fields[1]) == 16 && validMediaCode(string(fields[2])) {
			return string(fields[2]), event
		}
	}
	return "", event
}

func scanXZYH(path string, f io.ReaderAt, size int64) (*Recording, error) {
	frames, err := readXZYHFrames(f, size)
	if err != nil {
		return nil, err
	}
	if len(frames) == 0 || frames[0].Kind != 2 || !frames[0].Key {
		return nil, fmt.Errorf("recording does not start at a video keyframe")
	}
	first := frames[0]
	code, event := xzyhMetadata(path)
	if code == "" {
		return nil, fmt.Errorf("missing encryption metadata; keep the recording’s original text and image sidecars")
	}
	rec := &Recording{Name: filepath.Base(path), Path: path, Start: first.Wall, Bytes: size, Code: code, Event: event, Format: "XZYH", Width: first.Width, Height: first.Height, Step: first.Step}
	last := int64(-1)
	for _, r := range frames {
		if r.Kind != 2 {
			continue
		}
		if r.PTS <= last {
			return nil, fmt.Errorf("non-increasing video timestamps")
		}
		last = r.PTS
		rec.End = r.Wall + r.Step
		rec.LastPTS = r.PTS
		if r.Key {
			rec.Points = append(rec.Points, SeekPoint{r.Wall, r.Offset, r.PTS})
		}
	}
	return rec, nil
}

func firstSourceFrame(f io.ReaderAt, size int64) (Frame, error) {
	var signature [4]byte
	if _, err := f.ReadAt(signature[:], 0); err == nil && string(signature[:]) == "XZYH" {
		r, _, _, err := xzyhHeader(f, 0, size)
		return r, err
	}
	return readHeader(f, 0, size)
}

func frameData(f io.ReaderAt, r Frame, key []byte) ([]byte, error) {
	b, err := payload(f, r)
	if err != nil || r.Kind != 2 || !r.Key {
		return b, err
	}
	if len(r.Parts) == 0 {
		return decryptPrefix(b, key)
	}
	// Continuation fragments do not start with an Annex B marker. The first
	// fragment determines whether the whole frame is encrypted.
	if bytes.HasPrefix(b, []byte{0, 0, 0, 1}) || bytes.HasPrefix(b, []byte{0, 0, 1}) {
		return b, nil
	}
	cipher, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	pos := 0
	for _, part := range r.Parts {
		if part.Length < 128 {
			return nil, fmt.Errorf("incomplete encrypted XZYH fragment")
		}
		for n := 0; n < 128; n += 16 {
			cipher.Decrypt(b[pos+n:pos+n+16], b[pos+n:pos+n+16])
		}
		pos += part.Length
	}
	if !(len(b) >= 5 && bytes.HasPrefix(b, []byte{0, 0, 0, 1}) && b[4]&31 == 7) {
		return nil, fmt.Errorf("key did not unlock this recording")
	}
	return b, nil
}

func frameStep(rec *Recording) int64 {
	if rec.Step > 0 {
		return rec.Step
	}
	return 67
}

func scanRecording(path string) (*Recording, error) {
	f, err := openSource(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var signature [4]byte
	if _, err := f.ReadAt(signature[:], 0); err == nil && string(signature[:]) == "XZYH" {
		return scanXZYH(path, f, st.Size())
	}
	first, err := readHeader(f, 0, st.Size())
	if err != nil {
		return nil, err
	}
	if first.Kind != 2 || !first.Key {
		return nil, fmt.Errorf("recording does not start at a video keyframe")
	}
	rec := &Recording{Name: filepath.Base(path), Path: path, Start: first.Wall, Bytes: st.Size(), Partial: strings.HasSuffix(path, ".tmp"), Code: first.Code, Width: first.Width, Height: first.Height}
	indexPath := strings.TrimSuffix(path, ".tmp") + ".txt"
	idx, err := openSource(indexPath)
	if err == nil {
		s := bufio.NewScanner(idx)
		for s.Scan() {
			var p SeekPoint
			if _, err := fmt.Sscan(s.Text(), &p.Wall, &p.Offset, &p.PTS); err != nil {
				rec.Points = nil
				break
			}
			if p.Offset < 0 || p.Offset >= st.Size() || (len(rec.Points) > 0 && p.Offset <= rec.Points[len(rec.Points)-1].Offset) {
				rec.Points = nil
				break
			}
			rec.Points = append(rec.Points, p)
		}
		idx.Close()
		if s.Err() != nil {
			return nil, s.Err()
		}
	}
	if len(rec.Points) > 0 {
		for _, p := range rec.Points {
			r, e := readHeader(f, p.Offset, st.Size())
			if e != nil || r.Kind != 2 || !r.Key || r.Wall != p.Wall || r.PTS != p.PTS {
				rec.Points = nil
				break
			}
		}
	}
	offset := int64(0)
	buildIndex := len(rec.Points) == 0
	if !buildIndex {
		offset = rec.Points[len(rec.Points)-1].Offset
	}
	for offset < st.Size() {
		r, e := readHeader(f, offset, st.Size())
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		if r.Kind == 2 {
			rec.End = r.Wall + 67
			rec.LastPTS = r.PTS
			if buildIndex && r.Key {
				rec.Points = append(rec.Points, SeekPoint{r.Wall, r.Offset, r.PTS})
			}
		}
		offset += 116 + int64(r.Length)
	}
	if len(rec.Points) == 0 || rec.End <= rec.Start {
		return nil, fmt.Errorf("no playable frames")
	}
	return rec, nil
}

// Event folders are explicit provenance, not a motion classification. Seek
// indexes and continuous-recording boundaries must never become event markers.
func eventFolder(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(filepath.Dir(path)), "/") {
		switch strings.ToLower(part) {
		case "event", "events", "eventrecord":
			return true
		}
	}
	return false
}

func scanLibrary(ctx context.Context, root string, progress func(ScanProgress)) (*Library, error) {
	root, err := directoryPath(root)
	if err != nil {
		return nil, err
	}
	lib := &Library{Name: filepath.Base(root), Root: root, Keys: map[string][]byte{}, Warnings: []string{}, Events: []Event{}, cache: map[int]*Details{}}
	if strings.HasPrefix(root, "card:") {
		if card, rel, e := resolveCardPath(root); e == nil && rel == "." {
			lib.Name = card.name
		}
	}
	type candidate struct {
		path  string
		start int64
		event bool
	}
	var candidates []candidate
	count := 0
	var verified []Interval
	discovering := true
	report := func(name string, activeStart int64) {
		if progress != nil {
			// Publish immutable snapshots; the UI retains the date currently being read.
			progress(ScanProgress{Count: count, Name: name, Verified: len(lib.Recordings), Bytes: lib.Bytes, Intervals: append([]Interval(nil), verified...), ActiveStart: activeStart, Total: len(candidates), Discovering: discovering})
		}
	}
	err = walkSource(root, func(path string, d os.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil {
			lib.Warnings = append(lib.Warnings, filepath.Base(path)+": could not read")
			return nil
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "recovery" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		candidateFile, inEvents := recordingCandidate(path, d.Name())
		if !candidateFile {
			return nil
		}
		// Read only the first header during discovery. Sorting by actual timestamps
		// keeps dates together even when event and continuous folders are separate.
		start := int64(0)
		if f, err := openSource(path); err == nil {
			if st, err := f.Stat(); err == nil {
				if first, err := firstSourceFrame(f, st.Size()); err == nil {
					start = first.Wall
				}
			}
			f.Close()
		}
		candidates = append(candidates, candidate{path, start, inEvents})
		if len(candidates)%64 == 0 {
			report(d.Name(), 0)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i].start, candidates[j].start
		if a == 0 {
			return false
		}
		if b == 0 {
			return true
		}
		return a < b
	})
	discovering = false
	for _, c := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		name := filepath.Base(c.path)
		report(name, c.start)
		rec, e := scanRecording(c.path)
		count++
		if e != nil {
			if c.event {
				lib.UnsupportedEvents++
			} else {
				lib.Warnings = append(lib.Warnings, name+": "+e.Error())
			}
		} else {
			rec.Event = rec.Event || c.event
			lib.Recordings = append(lib.Recordings, rec)
			lib.Bytes += rec.Bytes
			verified = append(verified, Interval{rec.Start, rec.End})
		}
		report(name, c.start)
	}
	if len(lib.Recordings) == 0 {
		if lib.UnsupportedEvents > 0 {
			return nil, fmt.Errorf("Found %d event recording files, but their format is not supported. No playable recordings were found in this folder.", lib.UnsupportedEvents)
		}
		return nil, fmt.Errorf("No supported recordings found. Select the entire SD card, its record/alldayrecord folder, or a copied date folder. Original timestamp-named files are required.")
	}
	sort.Slice(lib.Recordings, func(i, j int) bool {
		a, b := lib.Recordings[i], lib.Recordings[j]
		if a.Start == b.Start {
			return a.End > b.End
		}
		return a.Start < b.Start
	})
	for i, r := range lib.Recordings {
		r.ID = i
		if r.Event {
			lib.Events = append(lib.Events, Event{i, r.Start, r.End})
		}
		if len(lib.Intervals) > 0 && r.Start-lib.Intervals[len(lib.Intervals)-1].End <= 250 {
			last := &lib.Intervals[len(lib.Intervals)-1]
			last.End = max(last.End, r.End)
		} else {
			lib.Intervals = append(lib.Intervals, Interval{r.Start, r.End})
		}
	}
	return lib, nil
}

func (l *Library) details(rec *Recording) (*Details, error) {
	l.cacheMu.Lock()
	defer l.cacheMu.Unlock()
	if d := l.cache[rec.ID]; d != nil {
		return d, nil
	}
	f, err := openSource(rec.Path)
	if err != nil {
		return nil, fmt.Errorf("Cannot read recording. Reconnect the SD card and try again.")
	}
	defer f.Close()
	d := &Details{}
	if rec.Format == "XZYH" {
		d.Frames, err = readXZYHFrames(f, rec.Bytes)
		if err != nil {
			return nil, err
		}
	} else {
		for offset := int64(0); ; {
			r, err := readHeader(f, offset, rec.Bytes)
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			d.Frames = append(d.Frames, r)
			offset += 116 + int64(r.Length)
		}
	}
	audioIndex := int64(0)
	for i := range d.Frames {
		r := &d.Frames[i]
		if r.Kind != 1 {
			continue
		}
		r.AudioIndex = audioIndex
		if audioIndex == 0 {
			d.AudioStart = r.PTS
			b, e := payload(f, *r)
			if e != nil {
				return nil, e
			}
			_, rate, channels, asc, e := parseADTS(b)
			if e != nil {
				return nil, e
			}
			d.AudioRate, d.AudioChannels, d.ASC = rate, channels, asc
		}
		audioIndex++
	}
	if d.AudioRate == 0 {
		return nil, fmt.Errorf("Unsupported recording: missing AAC audio")
	}
	if len(l.cacheOrder) >= 4 {
		delete(l.cache, l.cacheOrder[0])
		l.cacheOrder = l.cacheOrder[1:]
	}
	l.cacheOrder = append(l.cacheOrder, rec.ID)
	l.cache[rec.ID] = d
	return d, nil
}

func (l *Library) unlock(serial string) error {
	serial = strings.ToUpper(strings.TrimSpace(serial))
	if len(serial) != 16 {
		return fmt.Errorf("Enter the 16-character camera serial number.")
	}
	for _, c := range serial {
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return fmt.Errorf("The serial number should contain only letters and numbers.")
		}
	}
	keys := map[string][]byte{}
	offset, suffix := -1, -1
	for _, r := range l.Recordings {
		f, err := openSource(r.Path)
		if err != nil {
			return err
		}
		prefix := make([]byte, 128)
		prefixOffset := int64(116)
		if r.Format == "XZYH" {
			first, _, _, e := xzyhHeader(f, 0, r.Bytes)
			if e != nil {
				f.Close()
				return e
			}
			prefixOffset = first.Parts[0].Offset
		}
		_, err = f.ReadAt(prefix, prefixOffset)
		f.Close()
		if err != nil {
			return err
		}
		if k := keys[r.Code]; k != nil {
			if _, err := decryptPrefix(prefix, k); err != nil {
				return fmt.Errorf("Recordings from another camera may be present (%s). Select one camera’s recording folder.", r.Name)
			}
			continue
		}
		var key []byte
		if offset >= 0 {
			key, err = deriveKey(serial, r.Code, offset, suffix)
			if err == nil {
				_, err = decryptPrefix(prefix, key)
			}
		}
		if offset < 0 || err != nil {
			key, offset, suffix, err = calibrate(serial, r.Code, prefix)
			if err != nil {
				return err
			}
		}
		keys[r.Code] = key
	}
	l.mu.Lock()
	l.Keys = keys
	l.Unlocked = true
	l.mu.Unlock()
	return nil
}

// Media key derivation and decryption.

// The v1 media key derivation follows John Kelley’s implementation (MIT).
// See THIRD_PARTY_NOTICES.md. No camera-specific serial or key is compiled in.
func deriveKey(serial, code string, offset, suffix int) ([]byte, error) {
	if len(code) != 10 || !strings.HasPrefix(code, "01") {
		return nil, fmt.Errorf("unsupported encryption code")
	}
	rand, err := strconv.ParseUint(code[2:], 10, 64)
	if err != nil {
		return nil, err
	}
	n := min(len(serial), 16)
	if offset > n {
		return nil, fmt.Errorf("invalid serial offset")
	}
	seed := md5.Sum([]byte(fmt.Sprintf("%d%d", 1000-suffix, rand)))
	h := sha256.Sum256([]byte("01" + serial[offset:n] + strconv.Itoa(suffix) + strings.ToUpper(hex.EncodeToString(seed[:]))))
	for i := range h {
		a := int(h[i])
		j := i + 1
		if j == 32 {
			j = 10
		}
		b := int(h[j])
		if i%2 == 0 {
			if !(a >= 125 && b > 124) {
				h[i] = byte(a + b)
			}
		} else if !(a <= 126 && b < 127) {
			if a < b {
				h[i] = byte(b - a)
			} else {
				h[i] = byte(a - b)
			}
		}
	}
	return []byte(strings.ToUpper(hex.EncodeToString(h[16:24]))), nil
}

func decryptPrefix(data, key []byte) ([]byte, error) {
	out := append([]byte(nil), data...)
	if bytes.HasPrefix(out, []byte{0, 0, 0, 1}) || bytes.HasPrefix(out, []byte{0, 0, 1}) {
		return out, nil
	}
	if len(out) < 128 {
		return nil, fmt.Errorf("incomplete encrypted keyframe")
	}
	cipher, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	for n := 0; n < 128; n += 16 {
		cipher.Decrypt(out[n:n+16], out[n:n+16])
	}
	if !(len(out) >= 5 && bytes.HasPrefix(out, []byte{0, 0, 0, 1}) && out[4]&31 == 7) {
		return nil, fmt.Errorf("key did not unlock this recording")
	}
	return out, nil
}

func calibrate(serial, code string, prefix []byte) ([]byte, int, int, error) {
	for offset := 0; offset < min(len(serial), 16); offset++ {
		for suffix := 0; suffix <= 256; suffix++ {
			key, err := deriveKey(serial, code, offset, suffix)
			if err != nil {
				return nil, 0, 0, err
			}
			if _, err = decryptPrefix(prefix, key); err == nil {
				return key, offset, suffix, nil
			}
		}
	}
	return nil, 0, 0, fmt.Errorf("That serial number did not unlock the recordings. Check the number on this camera’s label and try again.")
}

// Playback and export planning.

type Segment struct {
	Record   int   `json:"record"`
	Point    int   `json:"point"`
	Start    int64 `json:"start"`
	End      int64 `json:"end"`
	Base     int64 `json:"base"`
	Duration int64 `json:"duration"`
}
type Playback struct {
	MIME     string    `json:"mime"`
	Init     string    `json:"init"`
	Segments []Segment `json:"segments"`
	Offset   float64   `json:"offset"`
	Duration float64   `json:"duration"`
}

func (l *Library) codec(rec *Recording, point int) (Codec, error) {
	d, e := l.details(rec)
	if e != nil {
		return Codec{}, e
	}
	f, e := openSource(rec.Path)
	if e != nil {
		return Codec{}, e
	}
	defer f.Close()
	index := sort.Search(len(d.Frames), func(i int) bool { return d.Frames[i].Offset >= rec.Points[point].Offset })
	if index >= len(d.Frames) {
		return Codec{}, fmt.Errorf("missing keyframe")
	}
	r := d.Frames[index]
	l.mu.RLock()
	key := l.Keys[rec.Code]
	l.mu.RUnlock()
	data, e := frameData(f, r, key)
	if e != nil {
		return Codec{}, e
	}
	return codecFromFrame(data, r, d)
}

func pointDuration(r *Recording, i int) int64 {
	end := r.LastPTS + frameStep(r)
	if i+1 < len(r.Points) {
		end = r.Points[i+1].PTS
	}
	return end - r.Points[i].PTS
}

func (l *Library) playback(at int64) (*Playback, error) {
	l.mu.RLock()
	unlocked := l.Unlocked
	l.mu.RUnlock()
	if !unlocked {
		return nil, fmt.Errorf("Unlock this card first.")
	}
	p := &Playback{}
	base := int64(0)
	lastEnd := int64(0)
	for _, r := range l.Recordings {
		if r.End <= at {
			continue
		}
		if r.End <= lastEnd {
			continue
		}
		for i, point := range r.Points {
			duration := pointDuration(r, i)
			end := point.Wall + duration
			if end <= at || duration <= 0 {
				continue
			}
			if len(p.Segments) > 0 && point.Wall < lastEnd-1000 {
				continue
			}
			if len(p.Segments) == 0 {
				c, e := l.codec(r, i)
				if e != nil {
					return nil, e
				}
				p.MIME = c.MIME()
				p.Init = base64.StdEncoding.EncodeToString(initMP4(c))
				p.Offset = float64(max(int64(0), at-point.Wall)) / 1000
			}
			p.Segments = append(p.Segments, Segment{r.ID, i, point.Wall, end, base, duration})
			base += duration
			lastEnd = max(lastEnd, end)
		}
	}
	if len(p.Segments) == 0 {
		return nil, fmt.Errorf("No recording is available at or after that time.")
	}
	p.Duration = float64(base) / 1000
	return p, nil
}

func (l *Library) fragment(record, point int, base int64) ([]byte, error) {
	if record < 0 || record >= len(l.Recordings) {
		return nil, fmt.Errorf("unknown recording")
	}
	rec := l.Recordings[record]
	if point < 0 || point >= len(rec.Points) {
		return nil, fmt.Errorf("unknown recording segment")
	}
	d, e := l.details(rec)
	if e != nil {
		return nil, e
	}
	f, e := openSource(rec.Path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	p := rec.Points[point]
	end := rec.Bytes
	if point+1 < len(rec.Points) {
		end = rec.Points[point+1].Offset
	}
	l.mu.RLock()
	key := append([]byte(nil), l.Keys[rec.Code]...)
	l.mu.RUnlock()
	if len(key) == 0 {
		return nil, fmt.Errorf("Unlock this card first.")
	}
	startIndex := sort.Search(len(d.Frames), func(i int) bool { return d.Frames[i].Offset >= p.Offset })
	var video, audio []Sample
	for _, r := range d.Frames[startIndex:] {
		if r.Offset >= end {
			break
		}
		data, e := frameData(f, r, key)
		if e != nil {
			return nil, e
		}
		if r.Kind == 2 {
			data, e = avccSample(data)
			if e != nil {
				return nil, e
			}
			video = append(video, Sample{Data: data, DTS: base + r.PTS - p.PTS, Duration: 67, Key: r.Key})
		} else {
			data, _, _, _, e = parseADTS(data)
			if e != nil {
				return nil, e
			}
			ts := base + d.AudioStart + r.AudioIndex*1024*1000/int64(d.AudioRate) - p.PTS
			if ts >= 0 {
				audio = append(audio, Sample{Data: data, DTS: ts, Duration: uint32(1024 * 1000 / d.AudioRate), Key: true})
			}
		}
	}
	for i := range video {
		next := base + pointDuration(rec, point)
		if i+1 < len(video) {
			next = video[i+1].DTS
		}
		video[i].Duration = uint32(max(int64(1), next-video[i].DTS))
	}
	return fragment(uint32(point+1), video, audio), nil
}

type ExportRange struct {
	Record     *Recording
	Start, End int64
}
type ExportPlan struct {
	Start    int64         `json:"start"`
	End      int64         `json:"end"`
	Duration int64         `json:"duration"`
	Missing  int64         `json:"missing"`
	Files    int           `json:"files"`
	Ranges   []ExportRange `json:"-"`
}

func (l *Library) plan(start, end int64) (*ExportPlan, error) {
	if start >= end {
		return nil, fmt.Errorf("The end time must be after the start time.")
	}
	if len(l.Intervals) == 0 || start < l.Intervals[0].Start-1000 || end > l.Intervals[len(l.Intervals)-1].End+1000 {
		return nil, fmt.Errorf("Choose a range within this card’s recording dates.")
	}
	p := &ExportPlan{Start: start, End: end}
	lastEnd := start
	for _, r := range l.Recordings {
		a, b := max(start, r.Start, lastEnd), min(end, r.End)
		if a >= b {
			continue
		}
		if lastEnd > r.Start && lastEnd > start {
			i := sort.Search(len(r.Points), func(i int) bool { return r.Points[i].Wall >= lastEnd })
			if i == len(r.Points) {
				continue
			}
			a = max(a, r.Points[i].Wall)
		}
		if a >= b {
			continue
		}
		p.Ranges = append(p.Ranges, ExportRange{r, a, b})
		p.Duration += b - a
		lastEnd = b
	}
	p.Files = len(p.Ranges)
	p.Missing = max(int64(0), end-start-p.Duration)
	if p.Files == 0 {
		return nil, fmt.Errorf("There is no footage in that range. Choose one of the recorded intervals.")
	}
	return p, nil
}

func (l *Library) export(ctx context.Context, p *ExportPlan, path string, progress func(float64)) (int64, error) {
	var writer *MP4Writer
	success := false
	defer func() {
		if !success && writer != nil {
			writer.file.Close()
			os.Remove(path)
		}
	}()
	base, trim := int64(0), int64(0)
	for rangeIndex, part := range p.Ranges {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		rec := part.Record
		d, e := l.details(rec)
		if e != nil {
			return 0, e
		}
		point := sort.Search(len(rec.Points), func(i int) bool { return rec.Points[i].Wall > part.Start }) - 1
		if point < 0 {
			point = 0
		}
		sp := rec.Points[point]
		endPTS := rec.LastPTS + frameStep(rec)
		for _, r := range d.Frames {
			if r.Kind == 2 && r.Wall >= part.End {
				endPTS = r.PTS
				break
			}
		}
		// Trim the last displayed frame to the chosen end if the endpoint falls inside it.
		for i := len(d.Frames) - 1; i >= 0; i-- {
			r := d.Frames[i]
			if r.Kind == 2 && r.Wall < part.End {
				endPTS = min(endPTS, r.PTS+max(int64(1), part.End-r.Wall))
				break
			}
		}
		rawEnd := base + endPTS - sp.PTS
		if rawEnd <= base {
			continue
		}
		if writer == nil {
			c, e := l.codec(rec, point)
			if e != nil {
				return 0, e
			}
			writer, e = newMP4Writer(path, c)
			if e != nil {
				return 0, e
			}
			trim = max(int64(0), part.Start-sp.Wall)
		}
		f, e := openSource(rec.Path)
		if e != nil {
			return 0, e
		}
		l.mu.RLock()
		key := append([]byte(nil), l.Keys[rec.Code]...)
		l.mu.RUnlock()
		startIndex := sort.Search(len(d.Frames), func(i int) bool { return d.Frames[i].Offset >= sp.Offset })
		for i, r := range d.Frames[startIndex:] {
			if i%128 == 0 {
				if ctx.Err() != nil {
					f.Close()
					return 0, ctx.Err()
				}
				progress((float64(rangeIndex) + float64(i)/float64(len(d.Frames)-startIndex)) / float64(p.Files))
			}
			video := r.Kind == 2
			ts := base + r.PTS - sp.PTS
			if !video {
				ts = base + d.AudioStart + r.AudioIndex*1024*1000/int64(d.AudioRate) - sp.PTS
			}
			if ts < base || ts >= rawEnd {
				continue
			}
			data, e := frameData(f, r, key)
			if e != nil {
				f.Close()
				return 0, e
			}
			duration := uint32(67)
			if video {
				data, e = avccSample(data)
			} else {
				data, _, _, _, e = parseADTS(data)
				duration = uint32(1024 * 1000 / d.AudioRate)
			}
			if e != nil {
				f.Close()
				return 0, e
			}
			if e = writer.add(video, Sample{data, ts, duration, video && r.Key || !video}); e != nil {
				f.Close()
				return 0, e
			}
		}
		f.Close()
		base = rawEnd
	}
	if writer == nil {
		return 0, fmt.Errorf("No complete video frames in this range.")
	}
	duration := base - trim
	if duration <= 0 {
		return 0, fmt.Errorf("Choose a longer clip.")
	}
	if e := writer.finish(duration, trim); e != nil {
		return 0, e
	}
	success = true
	progress(1)
	return duration, nil
}

// MP4 containers and media samples.

var be = binary.BigEndian

func u16(n int) []byte            { b := make([]byte, 2); be.PutUint16(b, uint16(n)); return b }
func u32(n uint32) []byte         { b := make([]byte, 4); be.PutUint32(b, n); return b }
func u64(n uint64) []byte         { b := make([]byte, 8); be.PutUint64(b, n); return b }
func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
func box(name string, parts ...[]byte) []byte {
	p := join(parts...)
	return join(u32(uint32(len(p)+8)), []byte(name), p)
}
func full(name string, version byte, flags uint32, parts ...[]byte) []byte {
	return box(name, join([]byte{version, byte(flags >> 16), byte(flags >> 8), byte(flags)}, join(parts...)))
}
func zeros(n int) []byte { return make([]byte, n) }
func matrix() []byte {
	return join(u32(0x10000), u32(0), u32(0), u32(0), u32(0x10000), u32(0), u32(0), u32(0), u32(0x40000000))
}
func ftyp() []byte { return box("ftyp", []byte("iso6"), u32(1), []byte("iso6isommp41avc3")) }

type Codec struct {
	SPS, PPS, ASC                 []byte
	Width, Height, Rate, Channels int
}

func (c Codec) MIME() string {
	return fmt.Sprintf("video/mp4; codecs=\"avc3.%02X%02X%02X, mp4a.40.2\"", c.SPS[1], c.SPS[2], c.SPS[3])
}

func nals(b []byte) [][]byte {
	type marker struct{ pos, n int }
	var marks []marker
	for i := 0; i+3 <= len(b); {
		if i+4 <= len(b) && bytes.Equal(b[i:i+4], []byte{0, 0, 0, 1}) {
			marks = append(marks, marker{i, 4})
			i += 4
		} else if bytes.Equal(b[i:i+3], []byte{0, 0, 1}) {
			marks = append(marks, marker{i, 3})
			i += 3
		} else {
			i++
		}
	}
	var out [][]byte
	for i, m := range marks {
		end := len(b)
		if i+1 < len(marks) {
			end = marks[i+1].pos
		}
		p := bytes.TrimRight(b[m.pos+m.n:end], "\x00")
		if len(p) > 0 {
			out = append(out, p)
		}
	}
	return out
}
func avccSample(data []byte) ([]byte, error) {
	ns := nals(data)
	if len(ns) == 0 {
		return nil, fmt.Errorf("invalid H.264 frame")
	}
	var b bytes.Buffer
	for _, n := range ns {
		b.Write(u32(uint32(len(n))))
		b.Write(n)
	}
	return b.Bytes(), nil
}
func codecFromFrame(data []byte, r Frame, d *Details) (Codec, error) {
	c := Codec{Width: r.Width, Height: r.Height, ASC: d.ASC, Rate: d.AudioRate, Channels: d.AudioChannels}
	for _, n := range nals(data) {
		switch n[0] & 31 {
		case 7:
			if c.SPS == nil {
				c.SPS = append([]byte(nil), n...)
			}
		case 8:
			if c.PPS == nil {
				c.PPS = append([]byte(nil), n...)
			}
		}
	}
	if len(c.SPS) < 4 || len(c.PPS) == 0 {
		return c, fmt.Errorf("keyframe lacks H.264 configuration")
	}
	return c, nil
}
func parseADTS(b []byte) ([]byte, int, int, []byte, error) {
	if len(b) < 7 || b[0] != 0xff || b[1]&0xf6 != 0xf0 {
		return nil, 0, 0, nil, fmt.Errorf("invalid AAC frame")
	}
	rates := []int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}
	fi := int((b[2] >> 2) & 15)
	if fi >= len(rates) {
		return nil, 0, 0, nil, fmt.Errorf("unsupported AAC sample rate")
	}
	channels := int(b[2]&1)<<2 | int(b[3]>>6)
	profile := (b[2] >> 6) + 1
	length := int(b[3]&3)<<11 | int(b[4])<<3 | int(b[5]>>5)
	head := 7
	if b[1]&1 == 0 {
		head = 9
	}
	if length != len(b) || head > length || b[6]&3 != 0 {
		return nil, 0, 0, nil, fmt.Errorf("unsupported AAC packet layout")
	}
	asc := []byte{profile<<3 | byte(fi>>1), byte(fi&1)<<7 | byte(channels)<<3}
	return b[head:], rates[fi], channels, asc, nil
}

type Sample struct {
	Data     []byte
	DTS      int64
	Duration uint32
	Key      bool
}
type SampleMeta struct {
	DTS      int64
	Duration uint32
	Size     uint32
	Offset   uint64
	Key      bool
}

func descriptor(tag byte, b []byte) []byte {
	n := len(b)
	var length []byte
	length = append(length, byte(n&127))
	for n >>= 7; n > 0; n >>= 7 {
		length = append([]byte{byte(n&127) | 128}, length...)
	}
	return join([]byte{tag}, length, b)
}
func sampleEntry(c Codec, video bool) []byte {
	if video {
		avcc := box("avcC", []byte{1, c.SPS[1], c.SPS[2], c.SPS[3], 255, 225}, u16(len(c.SPS)), c.SPS, []byte{1}, u16(len(c.PPS)), c.PPS)
		return box("avc3", zeros(6), u16(1), zeros(16), u16(c.Width), u16(c.Height), u32(0x480000), u32(0x480000), zeros(4), u16(1), zeros(32), u16(24), u16(65535), avcc, box("pasp", u32(1), u32(1)))
	}
	dec := descriptor(4, join([]byte{0x40, 0x15}, zeros(3), u32(0), u32(0), descriptor(5, c.ASC)))
	esds := full("esds", 0, 0, descriptor(3, join(u16(2), []byte{0}, dec, descriptor(6, []byte{2}))))
	return box("mp4a", zeros(6), u16(1), zeros(8), u16(c.Channels), u16(16), zeros(4), u32(uint32(c.Rate)<<16), esds)
}

func sampleTable(c Codec, video bool, samples []SampleMeta) []byte {
	stsd := full("stsd", 0, 0, u32(1), sampleEntry(c, video))
	var timing, sz, offsets, keys bytes.Buffer
	var runDur uint32
	var runCount uint32
	runN := uint32(0)
	flush := func() {
		if runCount > 0 {
			timing.Write(u32(runCount))
			timing.Write(u32(runDur))
			runN++
			runCount = 0
		}
	}
	for i, s := range samples {
		if s.Duration != runDur {
			flush()
			runDur = s.Duration
		}
		runCount++
		sz.Write(u32(s.Size))
		offsets.Write(u64(s.Offset))
		if s.Key {
			keys.Write(u32(uint32(i + 1)))
		}
	}
	flush()
	stts := full("stts", 0, 0, u32(runN), timing.Bytes())
	stsc := full("stsc", 0, 0, u32(0))
	if len(samples) > 0 {
		stsc = full("stsc", 0, 0, u32(1), u32(1), u32(1), u32(1))
	}
	stsz := full("stsz", 0, 0, u32(0), u32(uint32(len(samples))), sz.Bytes())
	co64 := full("co64", 0, 0, u32(uint32(len(samples))), offsets.Bytes())
	parts := [][]byte{stsd, stts, stsc, stsz, co64}
	if video && len(samples) > 0 {
		parts = append(parts, full("stss", 0, 0, u32(uint32(keys.Len()/4)), keys.Bytes()))
	}
	return box("stbl", parts...)
}

func track(c Codec, video bool, samples []SampleMeta, movieDuration, trim int64, fragmented bool) []byte {
	id := uint32(2)
	handler := "soun"
	name := "Sound\x00"
	volume := 256
	width, height := 0, 0
	mediaDuration := int64(0)
	firstDTS := int64(0)
	if video {
		id = 1
		handler = "vide"
		name = "Video\x00"
		volume = 0
		width = c.Width
		height = c.Height
	}
	if len(samples) > 0 {
		firstDTS = samples[0].DTS
		last := samples[len(samples)-1]
		mediaDuration = last.DTS + int64(last.Duration) - firstDTS
	}
	tkhd := full("tkhd", 0, 7, zeros(8), u32(id), zeros(4), u32(uint32(movieDuration)), zeros(8), u16(0), u16(0), u16(volume), u16(0), matrix(), u32(uint32(width)<<16), u32(uint32(height)<<16))
	mdhd := full("mdhd", 0, 0, zeros(8), u32(1000), u32(uint32(mediaDuration)), u16(0x55c4), u16(0))
	hdlr := full("hdlr", 0, 0, zeros(4), []byte(handler), zeros(12), []byte(name))
	mh := full("smhd", 0, 0, zeros(4))
	if video {
		mh = full("vmhd", 0, 1, zeros(8))
	}
	dinf := box("dinf", full("dref", 0, 0, u32(1), full("url ", 0, 1)))
	minf := box("minf", mh, dinf, sampleTable(c, video, samples))
	mdia := box("mdia", mdhd, hdlr, minf)
	var edts []byte
	if !fragmented {
		delay := max(int64(0), firstDTS-trim)
		mediaTrim := max(int64(0), trim-firstDTS)
		var edits []byte
		n := uint32(1)
		if delay > 0 {
			edits = join(u64(uint64(delay)), u64(^uint64(0)), u16(1), u16(0))
			n++
		}
		edits = join(edits, u64(uint64(max(int64(0), movieDuration-delay))), u64(uint64(mediaTrim)), u16(1), u16(0))
		edts = box("edts", full("elst", 1, 0, u32(n), edits))
	}
	return box("trak", tkhd, edts, mdia)
}
func moov(c Codec, video, audio []SampleMeta, duration, trim int64, fragmented bool) []byte {
	mvhd := full("mvhd", 0, 0, zeros(8), u32(1000), u32(uint32(duration)), u32(0x10000), u16(0x100), zeros(10), matrix(), zeros(24), u32(3))
	parts := [][]byte{mvhd, track(c, true, video, duration, trim, fragmented), track(c, false, audio, duration, trim, fragmented)}
	if fragmented {
		parts = append(parts, box("mvex", full("trex", 0, 0, u32(1), u32(1), zeros(12)), full("trex", 0, 0, u32(2), u32(1), zeros(12))))
	}
	return box("moov", parts...)
}
func initMP4(c Codec) []byte { return join(ftyp(), moov(c, nil, nil, 0, 0, true)) }

func fragment(sequence uint32, video, audio []Sample) []byte {
	traf := func(id uint32, s []Sample, offset int) []byte {
		if len(s) == 0 {
			return nil
		}
		var entries bytes.Buffer
		for _, p := range s {
			flags := uint32(0x01010000)
			if p.Key {
				flags = 0x02000000
			}
			entries.Write(u32(p.Duration))
			entries.Write(u32(uint32(len(p.Data))))
			entries.Write(u32(flags))
		}
		return box("traf", full("tfhd", 0, 0x020000, u32(id)), full("tfdt", 1, 0, u64(uint64(max(int64(0), s[0].DTS)))), full("trun", 0, 0x701, u32(uint32(len(s))), u32(uint32(offset)), entries.Bytes()))
	}
	var vb, ab bytes.Buffer
	for _, s := range video {
		vb.Write(s.Data)
	}
	for _, s := range audio {
		ab.Write(s.Data)
	}
	makeMoof := func(vOffset, aOffset int) []byte {
		return box("moof", full("mfhd", 0, 0, u32(sequence)), traf(1, video, vOffset), traf(2, audio, aOffset))
	}
	m := makeMoof(0, 0)
	m = makeMoof(len(m)+8, len(m)+8+vb.Len())
	return join(m, box("mdat", vb.Bytes(), ab.Bytes()))
}

type MP4Writer struct {
	file         *os.File
	video, audio []SampleMeta
	mdatOffset   int64
	codec        Codec
}

func newMP4Writer(path string, c Codec) (*MP4Writer, error) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	p := ftyp()
	if _, e = f.Write(p); e != nil {
		f.Close()
		return nil, e
	}
	w := &MP4Writer{file: f, mdatOffset: int64(len(p)), codec: c}
	_, e = f.Write(join(u32(1), []byte("mdat"), u64(0)))
	return w, e
}
func (w *MP4Writer) add(video bool, s Sample) error {
	pos, e := w.file.Seek(0, io.SeekCurrent)
	if e != nil {
		return e
	}
	if _, e = w.file.Write(s.Data); e != nil {
		return e
	}
	m := SampleMeta{DTS: s.DTS, Duration: s.Duration, Size: uint32(len(s.Data)), Offset: uint64(pos), Key: s.Key}
	if video {
		w.video = append(w.video, m)
	} else {
		w.audio = append(w.audio, m)
	}
	return nil
}
func (w *MP4Writer) finish(duration, trim int64) error {
	for _, list := range [][]SampleMeta{w.video, w.audio} {
		for i := 0; i+1 < len(list); i++ {
			delta := list[i+1].DTS - list[i].DTS
			if delta <= 0 {
				return fmt.Errorf("non-monotonic media timestamps")
			}
			list[i].Duration = uint32(delta)
		}
		if len(list) > 0 {
			last := &list[len(list)-1]
			last.Duration = uint32(max(int64(1), duration+trim-last.DTS))
		}
	}
	end, e := w.file.Seek(0, io.SeekCurrent)
	if e != nil {
		return e
	}
	if _, e = w.file.WriteAt(u64(uint64(end-w.mdatOffset)), w.mdatOffset+8); e != nil {
		return e
	}
	if _, e = w.file.Write(moov(w.codec, w.video, w.audio, duration, trim, false)); e != nil {
		return e
	}
	return w.file.Close()
}
