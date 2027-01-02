// Package share is the share-in module (SH1): what the phone and Windows send to the hub is kept, and the owner files it
// as a task, a note or a board row. Rules: rules.go. Contract: contract/share/README.md. Everything sent is text or
// a file from outside, so it is stored marked untrusted, and the hub never fetches a shared link.
package share

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
)

const (
	tblShares      = "shares"
	tblNotes       = "notes"
	householdOwner = "household"
	hubDevice      = "hub"
	maxFile        = 50 << 20 // a file or a body past this is refused with 413
	sharesPerHour  = 60       // shares a device an hour, past it 429
	hourMs         = 3600000
)

// SearchFields lists what search can find in this module. Text from outside is untrusted.
var SearchFields = []string{"title", "text", "subject", "url", "fileName"}

var inlineTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Caller is who sent a request, worked out by the hub: a person's device key, or the household token (no person).
type Caller struct {
	Person string
	Device string
	Sole   bool // Person is the home's only person, so rows with no person are theirs too (people.Unowned)
}

// owns says whether a row with this owner is the caller's.
func (c Caller) owns(owner string) bool {
	return owner == ownerOf(c) || c.Sole && people.Unowned(owner)
}

// Who returns the caller of a request.
type Who func(r *http.Request) Caller

// RowAdder files a share into a board ("wishlist" or "packages") as one row and returns the row's id. The boards
// module has no call to add a row yet, so the hub passes nil and a board filing is refused until one exists.
type RowAdder func(owner, board string, fields map[string]any) (string, error)

// Share is one thing sent to the hub (contract: shares).
type Share struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Text       string     `json:"text"`
	Subject    string     `json:"subject"`
	URL        *string    `json:"url"`
	FileName   *string    `json:"fileName"`
	FileSize   *int64     `json:"fileSize"`
	Mime       *string    `json:"mime"`
	FileRef    *string    `json:"fileRef"`
	Device     string     `json:"device"`
	At         int64      `json:"at"`
	Suggestion Suggestion `json:"suggestion"`
	Status     string     `json:"status"` // waiting | sent | filed | dismissed
	FiledAs    *FiledAs   `json:"filedAs"`
	To         *SentTo    `json:"to,omitempty"` // the device it is or was handed to
	Owner      string     `json:"owner"`
	Shared     bool       `json:"shared"`
	Untrusted  bool       `json:"untrusted"`
}

// FiledAs is what a filed share became.
type FiledAs struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Note is a note made from a share, or by hand (contract: notes).
type Note struct {
	ID        string  `json:"id"`
	Title     string  `json:"title"`
	Text      string  `json:"text"`
	Link      *string `json:"link"`
	FileRef   *string `json:"fileRef"`
	CreatedAt int64   `json:"createdAt"`
	Owner     string  `json:"owner"`
	Shared    bool    `json:"shared"`
	Untrusted bool    `json:"untrusted"`
}

// rec is the newest change of one id: its value and the time it was written.
type rec[T any] struct {
	ID string
	At int64
	V  T
}

// live returns the live rows of a table, newest change of each id, deleted ones left out, in seq order.
func live[T any](s *store.Store, tbl string) ([]rec[T], error) {
	cs, err := s.Latest(tbl)
	if err != nil {
		return nil, err
	}
	out := []rec[T]{}
	for _, c := range cs {
		if c.Deleted {
			continue
		}
		var v T
		if json.Unmarshal(c.Data, &v) != nil {
			store.Skip(c) // one bad row never takes the rest down
			continue
		}
		out = append(out, rec[T]{ID: c.ID, At: c.UpdatedAt, V: v})
	}
	return out, nil
}

// find returns the live row with this id.
func find[T any](s *store.Store, tbl, id string) (rec[T], bool, error) {
	rs, err := live[T](s, tbl)
	if err != nil {
		return rec[T]{}, false, err
	}
	for _, r := range rs {
		if r.ID == id {
			return r, true, nil
		}
	}
	return rec[T]{}, false, nil
}

// stamp returns now, moved past prev, so a write to the same id is always the newest.
func stamp(now, prev int64) int64 {
	if now <= prev {
		return prev + 1
	}
	return now
}

func put(s *store.Store, tbl, id string, at int64, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.Add([]store.Change{{Table: tbl, ID: id, UpdatedAt: at, DeviceID: hubDevice, Data: b}})
	return err
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// errBad is a 422: something the contract does not allow, named in the message.
type errBad string

func (e errBad) Error() string { return string(e) }

// Refuse is an error whose words are for the person, from a door in Ways.
func Refuse(words string) error { return errBad(words) }

// ErrTooLarge is a file past the limit; ErrNoFile is one that isn't in the folder.
var (
	ErrTooLarge = errors.New("file is too large")
	ErrNoFile   = errors.New("no such file")
)

// api holds what the routes share. mu serialises filing and the rate counts.
type api struct {
	s       *store.Store
	who     Who
	files   string
	addRow  RowAdder
	limit   int64
	perHour int
	now     func() int64
	ways    Ways

	mu    sync.Mutex
	sends map[string][]int64 // device -> share times within the last hour (shortcut: lost on restart)

	sentMu sync.Mutex // may be taken with mu held, never the other way round
	sent   map[string]Share
	takers map[string]taker // by device id
}

func newAPI(s *store.Store, who Who, files string, addRow RowAdder, ways Ways) *api {
	a := &api{s: s, who: who, files: files, addRow: addRow, limit: maxFile, perHour: sharesPerHour, ways: ways,
		now: func() int64 { return time.Now().UnixMilli() }, sends: map[string][]int64{}}
	a.loadSent()
	return a
}

// Routes mounts the share-in calls on mux and returns the cards that ring for what was sent to a phone or a tablet.
// files is the folder the hub keeps uploads in.
func Routes(mux *http.ServeMux, s *store.Store, who Who, files string, addRow RowAdder, ways Ways) cards.Source {
	a := newAPI(s, who, files, addRow, ways)
	a.register(mux)
	return a.cards
}

func (a *api) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/share", a.post)
	mux.HandleFunc("GET /v1/share", a.list)
	mux.HandleFunc("POST /v1/share/{id}/file", a.fileShare)
	mux.HandleFunc("POST /v1/share/{id}/dismiss", a.dismiss)
	mux.HandleFunc("GET /v1/files/{sha256}", a.getFile)
	a.sendRoutes(mux)
}

func ownerOf(c Caller) string {
	if c.Person == "" {
		return householdOwner
	}
	return c.Person
}

func writeErr(w http.ResponseWriter, err error) {
	var big *http.MaxBytesError
	var bad errBad
	switch {
	case errors.Is(err, ErrTooLarge), errors.As(err, &big):
		http.Error(w, "file is larger than 50 MB", http.StatusRequestEntityTooLarge)
	case errors.As(err, &bad):
		http.Error(w, string(bad), http.StatusUnprocessableEntity)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// allow counts a share from a device and says whether it is within the hourly limit.
func (a *api) allow(device string, now int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := device
	if key == "" {
		key = householdOwner
	}
	kept := a.sends[key][:0]
	for _, t := range a.sends[key] {
		if now-t < hourMs {
			kept = append(kept, t)
		}
	}
	if len(kept) >= a.perHour {
		a.sends[key] = kept
		return false
	}
	a.sends[key] = append(kept, now)
	return true
}

// headBuf keeps the first 512 bytes, which is what the content type is sniffed from.
type headBuf struct{ b []byte }

func (h *headBuf) Write(p []byte) (int, error) {
	if room := 512 - len(h.b); room > 0 {
		h.b = append(h.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// Upload is a file kept under its SHA-256. Mime is sniffed from its bytes.
type Upload struct {
	SHA  string
	Mime string
	Size int64
}

// Receive streams a file into the files folder, hashing and sniffing it on the way. Nothing is opened or run.
// A file past limit is ErrTooLarge. check, if set, sees the finished temporary file; its error refuses it before it is kept.
func Receive(files string, limit int64, src io.Reader, check func(tmp string, up Upload) error) (Upload, error) {
	if err := os.MkdirAll(files, 0o700); err != nil {
		return Upload{}, err
	}
	tmp, err := os.CreateTemp(files, "up-*")
	if err != nil {
		return Upload{}, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	head := &headBuf{}
	n, err := io.Copy(io.MultiWriter(tmp, h, head), io.LimitReader(src, limit+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Upload{}, err
	}
	if n > limit {
		return Upload{}, ErrTooLarge
	}
	up := Upload{SHA: hex.EncodeToString(h.Sum(nil)), Mime: http.DetectContentType(head.b), Size: n}
	if check != nil {
		if err := check(tmp.Name(), up); err != nil {
			return Upload{}, err
		}
	}
	final := filepath.Join(files, up.SHA)
	if _, err := os.Stat(final); err != nil {
		if err := os.Rename(tmp.Name(), final); err != nil {
			return Upload{}, err
		}
	}
	return up, nil
}

// Look sniffs a file that is kept already, by its path. SHA is left empty.
func Look(file string) (Upload, error) {
	f, err := os.Open(file)
	if err != nil {
		return Upload{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Upload{}, err
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	return Upload{Mime: http.DetectContentType(head[:n]), Size: st.Size()}, nil
}

// incoming is a share as it arrived: its parts, and the file if one came with it.
type incoming struct {
	in   Input
	file *Upload
	to   *fileReq // where it goes at once, if the sender said
}

func (a *api) read(r *http.Request) (incoming, error) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		return a.readMultipart(r)
	}
	var body struct {
		Kind    string         `json:"kind"`
		Text    string         `json:"text"`
		Subject string         `json:"subject"`
		URL     string         `json:"url"`
		Target  *Target        `json:"target"`
		Fields  map[string]any `json:"fields"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return incoming{}, errBad("the body is not JSON: " + err.Error())
	}
	if body.Kind != "link" && body.Kind != "text" {
		return incoming{}, errBad("kind must be link or text")
	}
	if body.Text == "" && body.URL == "" {
		return incoming{}, errBad("nothing to file: text or url is needed")
	}
	got := incoming{in: Input{Kind: body.Kind, Text: body.Text, Subject: body.Subject, URL: body.URL}}
	if body.Target != nil {
		got.to = &fileReq{*body.Target, body.Fields}
	}
	return got, nil
}

func (a *api) readMultipart(r *http.Request) (incoming, error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return incoming{}, errBad("the form is not multipart: " + err.Error())
	}
	var out incoming
	fields := map[string]string{}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return incoming{}, err
		}
		if err := a.part(&out, part, fields); err != nil {
			return incoming{}, err
		}
	}
	if out.to, err = readTarget(fields["target"], fields["fields"]); err != nil {
		return incoming{}, err
	}
	out.in.Kind = fields["kind"]
	out.in.Text, out.in.Subject, out.in.URL = fields["text"], fields["subject"], fields["url"]
	if out.file != nil {
		out.in.Kind = "file"
		if inlineTypes[out.file.Mime] {
			out.in.Kind = "image"
		}
		return out, nil
	}
	if out.in.Kind != "link" && out.in.Kind != "text" {
		return incoming{}, errBad("kind must be link or text")
	}
	if out.in.Text == "" && out.in.URL == "" {
		return incoming{}, errBad("nothing to file: text, url or file is needed")
	}
	return out, nil
}

func (a *api) part(out *incoming, part *multipart.Part, fields map[string]string) error {
	defer part.Close()
	if part.FormName() == "file" && part.FileName() != "" {
		up, err := Receive(a.files, a.limit, part, nil)
		if err != nil {
			return err
		}
		name := path.Base(strings.ReplaceAll(part.FileName(), `\`, "/"))
		out.file = &up
		out.in.FileName = name
		return nil
	}
	v, err := io.ReadAll(io.LimitReader(part, 64<<10))
	if err != nil {
		return err
	}
	fields[part.FormName()] = string(v)
	return nil
}

func (a *api) post(w http.ResponseWriter, r *http.Request) {
	c := a.who(r)
	owner, now := ownerOf(c), a.now()
	if !a.allow(c.Device, now) {
		http.Error(w, "too many shares from this device this hour", http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, a.limit+(1<<20))
	got, err := a.read(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	in := got.in
	raw := in.URL
	if FindMagnet(raw) != nil && FindMagnet(in.Text) == nil {
		in.Text = strings.TrimSpace(in.Text + " " + raw) // kept: a magnet is no web link, so url stays empty
	}
	if raw == "" && FindMagnet(in.Text) == nil { // a magnet names web addresses of its own
		raw = ExtractURL(in.Text)
	}
	sh := Share{ID: newID(), Kind: in.Kind, Text: in.Text, Subject: in.Subject, URL: nilPtr(CleanURL(raw)),
		Device: c.Device, At: now, Status: "waiting", Owner: owner, Untrusted: true}
	if f := got.file; f != nil {
		ref := "sha256:" + f.SHA
		sh.FileName, sh.FileSize, sh.Mime, sh.FileRef = &in.FileName, &f.Size, &f.Mime, &ref
		in.Kind = got.in.Kind
	}
	sh.Suggestion = Route(in, a.boardNames(owner))
	a.mu.Lock()
	defer a.mu.Unlock()
	said := map[string]any{"id": sh.ID, "suggestion": sh.Suggestion}
	if got.to != nil {
		if err := a.settle(r, &sh, *got.to); err != nil {
			var bad errBad
			if !errors.As(err, &bad) {
				log.Printf("share: %v", err)
				bad = "the hub could not do that"
			}
			said["error"] = string(bad) // nothing is lost: it waits under "To file"
		}
		said["status"], said["filedAs"] = sh.Status, sh.FiledAs
	}
	if err := a.keep(sh, now); err != nil {
		writeErr(w, err)
		return
	}
	reply(w, said)
}

func nilPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// boardNames lists the boards this owner can file into, by lower-cased name (the household's boards count too).
func (a *api) boardNames(owner string) []string {
	bs, err := live[struct {
		Name  string `json:"name"`
		Owner string `json:"owner"`
	}](a.s, "boards")
	if err != nil {
		return nil
	}
	var names []string
	for _, b := range bs {
		if b.V.Owner == owner || people.Unowned(b.V.Owner) {
			names = append(names, strings.ToLower(b.V.Name))
		}
	}
	return names
}

func (a *api) list(w http.ResponseWriter, r *http.Request) {
	c := a.who(r)
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "waiting"
	}
	rs, err := live[Share](a.s, tblShares)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := []Share{}
	for _, x := range rs {
		late := status == "waiting" && x.V.Status == "sent" && a.now()-x.V.To.At > 24*hourMs // nobody took it
		if c.owns(x.V.Owner) && (x.V.Status == status || late) {
			out = append(out, x.V)
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	} // newest write first
	reply(w, out)
}

type fileReq struct {
	Target Target         `json:"target"`
	Fields map[string]any `json:"fields"`
}

func (a *api) fileShare(w http.ResponseWriter, r *http.Request) {
	c := a.who(r)
	a.mu.Lock()
	defer a.mu.Unlock()
	cur, ok, err := find[Share](a.s, tblShares, r.PathValue("id"))
	if err != nil || !ok || !c.owns(cur.V.Owner) {
		if err != nil {
			writeErr(w, err)
			return
		}
		http.Error(w, "no such share", http.StatusNotFound)
		return
	}
	if cur.V.Status == "filed" {
		reply(w, map[string]any{"status": "filed", "filedAs": cur.V.FiledAs})
		return
	}
	if cur.V.Status == "dismissed" {
		http.Error(w, "this share was dismissed", http.StatusConflict)
		return
	}
	var req fileReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := a.settle(r, &cur.V, req); err != nil {
		writeErr(w, err)
		return
	}
	if err := a.keep(cur.V, stamp(a.now(), cur.At)); err != nil {
		writeErr(w, err)
		return
	}
	reply(w, map[string]any{"status": cur.V.Status, "filedAs": cur.V.FiledAs})
}

// file makes the task, note or board row the target names. A note or task keeps the share's file.
func (a *api) file(r *http.Request, owner string, sh Share, req fileReq) (FiledAs, error) {
	now := a.now()
	str := func(k string) string {
		v, _ := req.Fields[k].(string)
		return strings.TrimSpace(v)
	}
	switch req.Target.Type {
	case "task":
		title := str("title")
		if title == "" {
			return FiledAs{}, errBad("a task needs a title")
		}
		id := newID()
		row := map[string]any{"id": id, "title": title, "owner": owner, "shared": false, "untrusted": true}
		return FiledAs{"task", id}, put(a.s, "tasks", id, now, row)
	case "note":
		title := str("title")
		if title == "" {
			return FiledAs{}, errBad("a note needs a title")
		}
		n := Note{ID: newID(), Title: title, Text: str("text"), Link: nilPtr(str("link")), FileRef: sh.FileRef,
			CreatedAt: now, Owner: owner, Untrusted: true}
		return FiledAs{"note", n.ID}, put(a.s, tblNotes, n.ID, now, n)
	case "board":
		if req.Target.Board != "wishlist" && req.Target.Board != "packages" {
			return FiledAs{}, errBad("a board must be wishlist or packages")
		}
		if a.addRow == nil {
			return FiledAs{}, errBad("the boards module has no call to add a row yet; file it as a task or a note")
		}
		id, err := a.addRow(owner, req.Target.Board, req.Fields)
		if err != nil {
			return FiledAs{}, errBad(err.Error())
		}
		return FiledAs{"board", id}, nil
	case "thing":
		return a.toThing(r, sh, req)
	case "torrent":
		return a.toTorrentz(sh)
	}
	return FiledAs{}, errBad("target must be task, note, board, thing, torrent, device or hub")
}

func (a *api) dismiss(w http.ResponseWriter, r *http.Request) {
	c := a.who(r)
	a.mu.Lock()
	defer a.mu.Unlock()
	cur, ok, err := find[Share](a.s, tblShares, r.PathValue("id"))
	if err != nil || !ok || !c.owns(cur.V.Owner) {
		if err != nil {
			writeErr(w, err)
			return
		}
		http.Error(w, "no such share", http.StatusNotFound)
		return
	}
	switch cur.V.Status {
	case "filed":
		http.Error(w, "this share is already filed", http.StatusConflict)
		return
	case "waiting", "sent":
		cur.V.Status = "dismissed"
		if err := a.keep(cur.V, stamp(a.now(), cur.At)); err != nil {
			writeErr(w, err)
			return
		}
	}
	reply(w, map[string]any{"status": "dismissed"})
}

// getFile serves a file to its owner only.
func (a *api) getFile(w http.ResponseWriter, r *http.Request) {
	c := a.who(r)
	sha := r.PathValue("sha256")
	if !shaRe.MatchString(sha) {
		http.NotFound(w, r)
		return
	}
	ref := "sha256:" + sha
	name, owned, err := a.ownedName(c, ref)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	if err := Serve(w, a.files, sha, name); errors.Is(err, ErrNoFile) {
		http.NotFound(w, r)
	} else if err != nil {
		writeErr(w, err)
	}
}

// Serve writes the file kept in files under sha: an attachment unless it is a PNG, JPEG, WebP or GIF, sniffed from its bytes.
// Who may have it is the caller's to check. After an error nothing was written.
func Serve(w http.ResponseWriter, files, sha, name string) error {
	f, err := os.Open(filepath.Join(files, sha))
	if err != nil {
		return ErrNoFile
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	typ := http.DetectContentType(head[:n])
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	disp := "attachment"
	if inlineTypes[typ] {
		disp = "inline"
	}
	if name == "" {
		name = sha
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, f)
	return nil
}

// ownedName says whether the caller has a share or note that holds this file, and the share's file name.
func (a *api) ownedName(c Caller, ref string) (string, bool, error) {
	shs, err := live[Share](a.s, tblShares)
	if err != nil {
		return "", false, err
	}
	for _, x := range shs {
		handed := x.V.To != nil && c.Device != "" && x.V.To.Device == c.Device && x.V.Status != "dismissed"
		if (c.owns(x.V.Owner) || handed) && x.V.FileRef != nil && *x.V.FileRef == ref {
			name := ""
			if x.V.FileName != nil {
				name = *x.V.FileName
			}
			return name, true, nil
		}
	}
	ns, err := live[Note](a.s, tblNotes)
	if err != nil {
		return "", false, err
	}
	for _, x := range ns {
		if c.owns(x.V.Owner) && x.V.FileRef != nil && *x.V.FileRef == ref {
			return "", true, nil
		}
	}
	return "", false, nil
}
