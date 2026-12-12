package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	backendfile "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Recording recovery and card integration.

func TestRejectDamagedHeaders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken")
	h := make([]byte, 116)
	binary.LittleEndian.PutUint32(h, 128)
	binary.LittleEndian.PutUint32(h[4:], 112)
	binary.LittleEndian.PutUint32(h[8:], 1)
	h[12] = 2
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint64(h[28:], 1073001604000)
	os.WriteFile(path, h, 0600)
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if _, e = readHeader(f, 0, 116); e == nil {
		t.Fatal("truncated media payload was accepted")
	}
}

func TestIntegrationCard(t *testing.T) {
	root, serial := os.Getenv("EUFYLER_TEST_CARD"), os.Getenv("EUFYLER_TEST_SERIAL")
	if root == "" || serial == "" {
		t.Skip("Set EUFYLER_TEST_CARD and EUFYLER_TEST_SERIAL for read-only card integration tests")
	}
	l, e := scanLibrary(context.Background(), root, nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(l.Warnings) > 0 {
		t.Fatalf("unexpected scan warnings: %v", l.Warnings)
	}
	if e = l.unlock("0000000000000000"); e == nil {
		t.Fatal("wrong serial unlocked the fixture")
	}
	if e = l.unlock(serial); e != nil {
		t.Fatal(e)
	}
	dir := os.Getenv("EUFYLER_TEST_OUTPUT")
	if dir == "" {
		dir = t.TempDir()
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	p, e := l.playback(l.Recordings[0].Start + 6000)
	if e != nil {
		t.Fatal(e)
	}
	init, e := base64.StdEncoding.DecodeString(p.Init)
	if e != nil {
		t.Fatal(e)
	}
	preview := append([]byte(nil), init...)
	for _, s := range p.Segments[:min(4, len(p.Segments))] {
		data, e := l.fragment(s.Record, s.Point, s.Base)
		if e != nil {
			t.Fatal(e)
		}
		preview = append(preview, data...)
	}
	if e = os.WriteFile(filepath.Join(dir, "preview.mp4"), preview, 0600); e != nil {
		t.Fatal(e)
	}
	if len(l.Recordings) < 2 {
		t.Fatal("integration coverage requires at least two recording files")
	}
	first := l.Recordings[0]
	last := l.Recordings[len(l.Recordings)-1]
	tests := []struct {
		name       string
		start, end int64
	}{{"trim", first.Start + 5234, first.Start + 18890}, {"join", first.End - 6000, l.Recordings[1].Start + 6000}, {"partial", last.End - 18000, last.End}}
	if len(l.Intervals) > 2 {
		gap := l.Intervals[2]
		tests = append(tests, struct {
			name       string
			start, end int64
		}{"gap", l.Intervals[1].End - 8000, gap.Start + 8000})
	}
	for _, r := range l.Recordings {
		if r.Width != first.Width || r.Height != first.Height {
			tests = append(tests, struct {
				name       string
				start, end int64
			}{"resolution", r.Start, min(r.End, r.Start+90000)})
			break
		}
	}
	for _, tc := range tests {
		plan, e := l.plan(tc.start, tc.end)
		if e != nil {
			t.Fatal(tc.name, e)
		}
		path := filepath.Join(dir, tc.name+".mp4")
		os.Remove(path)
		duration, e := l.export(context.Background(), plan, path, func(float64) {})
		if e != nil {
			t.Fatal(tc.name, e)
		}
		if duration <= 0 {
			t.Fatal(tc.name, "empty export")
		}
		t.Logf("%s: requested=%d available=%d exported=%d ms", tc.name, tc.end-tc.start, plan.Duration, duration)
	}
	if len(l.Intervals) > 1 {
		if _, e := l.plan(l.Intervals[0].End+1, l.Intervals[1].Start-1); e == nil {
			t.Fatal("export entirely inside gap accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	plan, _ := l.plan(first.Start, first.End)
	path := filepath.Join(dir, "cancelled.mp4")
	if _, e = l.export(ctx, plan, path, func(float64) {}); e == nil {
		t.Fatal("cancelled export succeeded")
	}
	if _, e = os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("cancelled export left a file")
	}
	for _, r := range l.Recordings {
		if r.Format != "XZYH" {
			continue
		}
		plan, e := l.plan(r.Start, r.End)
		if e != nil {
			t.Fatal(e)
		}
		file := filepath.Join(dir, fmt.Sprintf("recording-%d.mp4", r.ID))
		os.Remove(file)
		if _, e := l.export(context.Background(), plan, file, func(float64) {}); e != nil {
			t.Fatal(e)
		}
	}
	t.Logf("Verified %d recordings, %d encryption keys, %d playback segments", len(l.Recordings), len(l.Keys), len(p.Segments))
}

// Scanning and event discovery.

func scanFixture(t *testing.T, root, relative string, start int64) {
	t.Helper()
	path := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 264)
	for i := 0; i < 2; i++ {
		h := data[i*132:]
		binary.LittleEndian.PutUint32(h, 128)
		binary.LittleEndian.PutUint32(h[4:], 112)
		binary.LittleEndian.PutUint32(h[8:], 1)
		h[12] = 2
		h[13] = 1
		binary.LittleEndian.PutUint32(h[16:], 16)
		binary.LittleEndian.PutUint64(h[20:], uint64(i*4000))
		binary.LittleEndian.PutUint64(h[28:], uint64(start+int64(i*4000)))
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestScanCoverageAndEventProvenance(t *testing.T) {
	root := t.TempDir()
	// Synthetic timestamps; no production recording metadata is used.
	start := int64(1073001604000)
	scanFixture(t, root, "record/alldayrecord/2004-01-02/00/1073001604000", start)
	scanFixture(t, root, "record/event/2004-01-02/1073001604000", start)
	scanFixture(t, root, "Camera00/events/2004-01-03/20040103000004.video", start+86400000)
	if err := os.WriteFile(filepath.Join(root, "Camera00/events/2004-01-03/unknown.zxvideo"), []byte("XZYH unsupported"), 0600); err != nil {
		t.Fatal(err)
	}
	// Sidecar text and a section table are not events.
	os.WriteFile(filepath.Join(root, "record/alldayrecord/2004-01-02/section"), make([]byte, 144), 0600)
	os.WriteFile(filepath.Join(root, "record/alldayrecord/2004-01-02/00/1073001604000.txt"), []byte("1073001604000 0 0\n"), 0600)
	var snapshots []ScanProgress
	lib, err := scanLibrary(context.Background(), root, func(p ScanProgress) { snapshots = append(snapshots, p) })
	if err != nil {
		t.Fatal(err)
	}
	if len(lib.Recordings) != 3 || len(lib.Events) != 2 || lib.UnsupportedEvents != 1 {
		t.Fatalf("records=%d events=%d unsupported=%d", len(lib.Recordings), len(lib.Events), lib.UnsupportedEvents)
	}
	if len(lib.Intervals) != 2 {
		t.Fatalf("overlapping footage double counted: %v", lib.Intervals)
	}
	if len(lib.Warnings) != 0 {
		t.Fatal(lib.Warnings)
	}
	if snapshots[len(snapshots)-1].Verified != 3 || snapshots[len(snapshots)-1].Count != 4 {
		t.Fatal("inaccurate scan progress")
	}
	var lastStart int64
	for _, p := range snapshots {
		if len(p.Intervals) != p.Verified {
			t.Fatal("scan snapshot was mutated")
		}
		if p.ActiveStart > 0 {
			if p.ActiveStart < lastStart {
				t.Fatal("scan revisited an already completed date")
			}
			lastStart = p.ActiveStart
		}
		if p.Total != 4 {
			t.Fatal("candidate count is inaccurate")
		}
	}
	if snapshots[0].ActiveStart != start || snapshots[0].Count != 0 {
		t.Fatal("active date was not announced before verification")
	}
	event := lib.Events[0]
	if !lib.Recordings[event.Record].Event || event.Start != start {
		t.Fatal("event is not linked to its source recording")
	}
	onlyEvent, err := scanLibrary(context.Background(), filepath.Join(root, "Camera00/events/2004-01-03"), nil)
	if err != nil || len(onlyEvent.Events) != 1 {
		t.Fatalf("direct event-folder scan failed: %v", err)
	}
}

func TestScanUnsupportedEventsAndCancellation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "event")
	os.Mkdir(dir, 0700)
	os.WriteFile(filepath.Join(dir, "20040102000000.zxvideo"), []byte("XZYH"), 0600)
	if _, err := scanLibrary(context.Background(), root, nil); err == nil {
		t.Fatal("unsupported event-only card accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanLibrary(ctx, root, nil); err != context.Canceled {
		t.Fatalf("cancellation error: %v", err)
	}
}

// HTTP session isolation.

func TestSessionIsolation(t *testing.T) {
	a := &App{phase: "choose", host: "127.0.0.1:8765", token: "test-session-token", ctx: context.Background(), jobs: map[string]*ExportJob{}}
	handler := a.routes()
	cases := []struct {
		name, path, host, origin, token string
		want                            int
	}{
		{"no cookie", "/api/state", a.host, "", "", 403},
		{"wrong cookie", "/api/state", a.host, "", "other-token", 403},
		{"DNS rebinding", "/api/state", "attacker.example", "", a.token, 403},
		{"cross origin", "/api/state", a.host, "https://attacker.example", a.token, 403},
		{"authorized", "/api/state", a.host, "http://" + a.host, a.token, 200},
		{"initial session", "/?token=" + a.token, a.host, "", "", 303},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://"+tc.host+tc.path, nil)
			r.Host = tc.host
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.token != "" {
				r.AddCookie(&http.Cookie{Name: "eufyler_session", Value: tc.token})
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status=%d, want %d", w.Code, tc.want)
			}
			if tc.name == "initial session" {
				cookies := w.Result().Cookies()
				if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
					t.Fatal("session cookie is missing security attributes")
				}
			}
		})
	}
}

// Source browsing, provisional detection, and platform inventory fixtures.
func TestFolderBrowserAndProbe(t *testing.T) {
	root := t.TempDir()
	scanFixture(t, root, "record/alldayrecord/2004-01-02/00/1073001604000", 1073001604000)
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("not a recording"), 0600)
	os.Mkdir(filepath.Join(root, ".private"), 0700)
	listing, err := browseDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Entries) != 2 || !listing.Entries[0].Directory || listing.Entries[0].Name != "record" || listing.Entries[1].Directory {
		t.Fatalf("unexpected listing: %+v", listing)
	}
	canonical, err := directoryPath(root)
	if err != nil {
		t.Fatal(err)
	}
	if listing.Parent != filepath.Dir(canonical) {
		t.Fatal("incorrect parent")
	}
	probe := probeFolder(context.Background(), root)
	if probe.Status != "found" || probe.Supported != 1 {
		t.Fatalf("expected header detection: %+v", probe)
	}
	if _, err := browseDirectory(filepath.Join(root, "notes.txt")); err == nil {
		t.Fatal("individual file accepted as folder")
	}
	if _, err := browseDirectory(filepath.Join(root, "disconnected")); err == nil {
		t.Fatal("missing folder accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if p := probeFolder(ctx, root); !p.Limited || p.Status == "found" {
		t.Fatalf("cancelled check: %+v", p)
	}
	outside := t.TempDir()
	scanFixture(t, outside, "1073001604000", 1073001604000)
	links := t.TempDir()
	if os.Symlink(outside, filepath.Join(links, "record")) == nil {
		if p := probeFolder(context.Background(), links); p.Status == "found" {
			t.Fatal("quick check followed a symlink")
		}
	}
	unsupported := t.TempDir()
	os.WriteFile(filepath.Join(unsupported, "clip.dat"), []byte("XZYH sample"), 0600)
	if p := probeFolder(context.Background(), unsupported); p.Status != "unsupported" || p.Unsupported != 1 {
		t.Fatalf("unsupported format: %+v", p)
	}
	os.WriteFile(filepath.Join(unsupported, "1073001604000"), []byte("invalid"), 0600)
	if p := probeFolder(context.Background(), unsupported); p.Supported != 0 {
		t.Fatal("filename was mistaken for a valid recording")
	}
}
func TestBrowserAPISessionAndScanValidation(t *testing.T) {
	root := t.TempDir()
	a := &App{phase: "ready", host: "127.0.0.1:8765", token: "test-session", ctx: context.Background(), jobs: map[string]*ExportJob{}}
	handler := a.routes()
	for _, endpoint := range []string{"/api/locations", "/api/browse?path=" + url.QueryEscape(root), "/api/probe?path=" + url.QueryEscape(root)} {
		r := httptest.NewRequest("GET", "http://"+a.host+endpoint, nil)
		r.Host = a.host
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("unauthenticated filesystem endpoint: %s %d", endpoint, w.Code)
		}
	}
	r := httptest.NewRequest("GET", "http://"+a.host+"/api/browse?path="+url.QueryEscape(root), nil)
	r.Host = a.host
	r.AddCookie(&http.Cookie{Name: "eufyler_session", Value: a.token})
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	var listing DirectoryListing
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &listing) != nil || listing.Entries == nil {
		t.Fatalf("authenticated folder browse: %d", w.Code)
	}
	if err := a.startScan(filepath.Join(root, "missing")); err == nil || a.phase != "ready" {
		t.Fatal("invalid selection discarded the existing viewer")
	}
}
func TestMacDeviceInventory(t *testing.T) {
	wrap := func(s string) []byte {
		return []byte(`<?xml version="1.0"?><plist version="1.0"><dict>` + s + `</dict></plist>`)
	}
	inventory := wrap(`<key>AllDisksAndPartitions</key><array><dict><key>DeviceIdentifier</key><string>disk0</string></dict><dict><key>DeviceIdentifier</key><string>disk9</string><key>Partitions</key><array><dict><key>DeviceIdentifier</key><string>disk9s1</string><key>Content</key><string>DOS_FAT_32</string><key>VolumeName</key><string>Sample &amp; card</string><key>MountPoint</key><string>/Volumes/Sample</string><key>Size</key><integer>1000</integer></dict><dict><key>DeviceIdentifier</key><string>disk9s2</string><key>Content</key><string>Linux</string><key>Size</key><integer>2000</integer></dict></array></dict></array>`)
	query := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name != "diskutil" {
			return nil, fmt.Errorf("unexpected command")
		}
		if args[0] == "list" {
			return inventory, nil
		}
		if args[len(args)-1] == "disk0" {
			return wrap(`<key>Internal</key><true/><key>Ejectable</key><false/>`), nil
		}
		return wrap(`<key>Internal</key><true/><key>Ejectable</key><true/>`), nil
	}
	cards, err := macCardLocations(context.Background(), query)
	if err != nil || len(cards) != 2 {
		t.Fatalf("inventory: %v %+v", err, cards)
	}
	if !cards[0].Available || cards[0].Name != "Sample & card" || cards[0].Bytes != 1000 {
		t.Fatalf("mounted card: %+v", cards[0])
	}
	if cards[1].Available || cards[1].Path != "" || cards[1].Format != "Linux" {
		t.Fatalf("unmounted card: %+v", cards[1])
	}
	if _, err := decodePlist([]byte("broken")); err == nil {
		t.Fatal("invalid plist accepted")
	}
}
func TestLinuxAndWindowsInventories(t *testing.T) {
	mounts := linuxMounts([]byte("22 1 8:1 / /media/Card\\040Copy rw - ext4 /dev/sdb1 rw\n23 1 0:1 / /proc rw - proc proc rw\n"))
	if len(mounts) != 1 || mounts[0].Path != "/media/Card Copy" || !mounts[0].Available {
		t.Fatalf("mounts: %+v", mounts)
	}
	devices, err := linuxDevices([]byte(`{"blockdevices":[{"name":"sdb","path":"/dev/sdb","type":"disk","rm":true,"children":[{"name":"sdb1","path":"/dev/sdb1","type":"part","fstype":"ext4","size":1000,"mountpoints":[null]}]}]}`))
	if err != nil || len(devices) != 1 || devices[0].Available || devices[0].Device != "/dev/sdb1" {
		t.Fatalf("devices: %+v %v", devices, err)
	}
	locations, err := windowsLocations([]byte(`{"volumes":[{"DeviceID":"R:","VolumeName":"Sample card","FileSystem":"FAT32","Size":1000,"DriveType":2},{"DeviceID":"S:","FileSystem":"","Size":null,"DriveType":2}],"partitions":[{"DiskNumber":7,"PartitionNumber":1,"Size":2000}]}`))
	if err != nil || len(locations) != 3 || locations[0].Path != `R:\` || !locations[0].Available || locations[1].Available || locations[2].Available {
		t.Fatalf("volumes: %+v %v", locations, err)
	}
	if !strings.Contains(locations[2].Device, "Partition 1") {
		t.Fatal("unmounted device identity missing")
	}
}

// Synthetic fixtures contain no device identities or footage.
func xzyhFixture(data []byte, stamp int64, flags uint16, audio bool) []byte {
	head := 38
	if audio {
		head = 32
	}
	h := make([]byte, head)
	copy(h, "XZYH")
	h[4] = 0x14
	if audio {
		h[4] = 0x15
	}
	binary.LittleEndian.PutUint32(h[6:], uint32(head+len(data)-16))
	binary.LittleEndian.PutUint16(h[10:], flags)
	binary.LittleEndian.PutUint32(h[16:], uint32(len(data)))
	if !audio {
		binary.LittleEndian.PutUint16(h[24:], 15)
		binary.LittleEndian.PutUint16(h[26:], 640)
		binary.LittleEndian.PutUint16(h[28:], 480)
	}
	binary.LittleEndian.PutUint64(h[head-8:], uint64(stamp))
	return append(h, data...)
}
func TestXZYHFragmentDecryptionAndValidation(t *testing.T) {
	stamp := int64(1073001604000)
	key := []byte("0123456789ABCDEF")
	cipher, _ := aes.NewCipher(key)
	first, continuation := bytes.Repeat([]byte{0xab}, 200), bytes.Repeat([]byte{0xcd}, 160)
	copy(first, []byte{0, 0, 0, 1, 0x27, 100, 0, 42})
	encrypt := func(data []byte) []byte {
		b := append([]byte(nil), data...)
		for i := 0; i < 128; i += 16 {
			cipher.Encrypt(b[i:i+16], b[i:i+16])
		}
		return b
	}
	a := xzyhFixture(encrypt(first), stamp, 0x103, false)
	b := xzyhFixture(encrypt(continuation), stamp, 3, false)
	audio := xzyhFixture([]byte{0xff, 0xf1, 0x60, 0x40, 0x01, 0x1f, 0xfc, 0}, stamp+20, 2, true)
	raw := join(a, audio, b)
	frames, err := readXZYHFrames(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(frames) != 2 || len(frames[0].Parts) != 2 {
		t.Fatalf("fragment indexing: %v %v", frames, err)
	}
	clear, err := frameData(bytes.NewReader(raw), frames[0], key)
	if err != nil || !bytes.Equal(clear, join(first, continuation)) {
		t.Fatal("fragment prefix decryption changed plaintext tails", err)
	}
	if _, err := decryptPrefix(encrypt(first), key); err != nil {
		t.Fatal("valid SPS priority bits rejected", err)
	}
	for name, data := range map[string][]byte{"unfinished": a, "truncated": raw[:len(raw)-1], "timestamp mismatch": join(a, xzyhFixture(encrypt(continuation), stamp+1, 3, false)), "bad signature": append([]byte("NOPE"), raw[4:]...)} {
		if _, err := readXZYHFrames(bytes.NewReader(data), int64(len(data))); err == nil {
			t.Fatal(name, "accepted")
		}
	}
}
func TestXZYHMetadataAndEvents(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "20040102030405.dat")
	data := xzyhFixture(bytes.Repeat([]byte{0}, 128), 1073001604000, 3, false)
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := scanRecording(name); err == nil {
		t.Fatal("missing key metadata accepted")
	}
	metadata := `{"table":"history_record_info","payload":{"ts":"0112345678","trigger_type":4,"account":"discard-me","device_sn":"discard-me"}}` + "\n"
	os.WriteFile(strings.TrimSuffix(name, ".dat")+".txt", []byte(metadata), 0600)
	lib, err := scanLibrary(context.Background(), root, nil)
	if err != nil || len(lib.Events) != 1 || lib.Recordings[0].Code != "0112345678" {
		t.Fatal("event sidecar", err)
	}
	encoded, _ := json.Marshal(lib)
	if bytes.Contains(encoded, []byte("discard-me")) || bytes.Contains(encoded, []byte("0112345678")) {
		t.Fatal("private sidecar fields exposed")
	}
	if probe := probeFolder(context.Background(), root); probe.Status != "found" {
		t.Fatal(probe)
	}
}
func TestExtCardReadOnlyFilesystem(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "fixture.img")
	const size = int64(16 * 1024 * 1024)
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err = file.Truncate(size); err != nil {
		t.Fatal(err)
	}
	filesystem, err := ext4.Create(backendfile.New(file, false), size, 0, 512, &ext4.Params{})
	if err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err = filesystem.Mkdir("Camera00"); err != nil {
		t.Fatal(err)
	}
	f, err := filesystem.OpenFile("Camera00/sample", os.O_CREATE|os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte("abcdefghij"))
	f.Close()
	file.Close()
	before, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	file, err = os.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	card, err := newExtCard(file, size, "SD card", "")
	if err != nil {
		file.Close()
		t.Fatal(err)
	}
	cardRegistry.Lock()
	cardRegistry.cards[card.id] = card
	cardRegistry.Unlock()
	defer func() { cardRegistry.Lock(); delete(cardRegistry.cards, card.id); cardRegistry.Unlock(); file.Close() }()
	root := "card:" + card.id + "/"
	listing, err := browseDirectory(root)
	if err != nil || listing.DisplayPath != "SD card:/" || len(listing.Entries) != 1 {
		t.Fatalf("browse: %+v %v", listing, err)
	}
	source, err := openSource(root + "Camera00/sample")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 3)
	if _, err = source.ReadAt(buf, 4); err != nil || string(buf) != "efg" {
		t.Fatal("random read", err)
	}
	if _, err = source.Read(buf); err != nil || string(buf) != "abc" {
		t.Fatal("ReadAt altered cursor", err)
	}
	source.Close()
	for _, bad := range []string{root + "../outside", root + "/etc/passwd", "card:missing/"} {
		if _, err := openSource(bad); err == nil {
			t.Fatal("invalid path accepted", bad)
		}
	}
	if _, err = (&boundedCard{file, size}).ReadAt(make([]byte, 2), size-1); err != io.ErrUnexpectedEOF {
		t.Fatal("partition boundary not enforced")
	}
	after, _ := os.ReadFile(filename)
	if sha256.Sum256(before) != sha256.Sum256(after) {
		t.Fatal("card contents changed")
	}
	if _, err = openExtCard(context.Background(), "/dev/disk0"); err == nil {
		t.Fatal("whole disk accepted")
	}
}
