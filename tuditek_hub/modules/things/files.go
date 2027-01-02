package things

import (
	"bufio"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"log"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tudy/tuditek-hub/modules/share"
)

const smallSide = 320 // pixels, the long side of a small picture

// refused is an answer that stops a file before it is kept.
type refused struct{ answer }

func (refused) Error() string { return "refused" }

// postFile takes a photo or a paper: multipart, kind and then file. Everything is checked before the file is kept.
func (m *Module) postFile(w http.ResponseWriter, r *http.Request, c Caller) (answer, error) {
	badForm := fail(http.StatusBadRequest, "bad-json")
	r.Body = http.MaxBytesReader(w, r.Body, maxFile+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		return badForm, nil
	}
	if _, ok, err := m.seen(c, r.PathValue("id")); err != nil {
		return answer{}, err
	} else if !ok {
		return notFound, nil
	}
	kind := ""
	for {
		part, err := mr.NextPart()
		if err != nil { // also the end: no file came
			return badForm, nil
		}
		switch part.FormName() {
		case "kind":
			b, _ := io.ReadAll(io.LimitReader(part, 64))
			kind = string(b)
		case "file":
			if kind == "" {
				return badForm, nil
			}
			return m.keepFile(c, r.PathValue("id"), kind, part)
		}
	}
}

func (m *Module) keepFile(c Caller, id, kind string, part *multipart.Part) (answer, error) {
	src := &source{r: part}
	f := File{Kind: kind, Name: fileName(part.FileName(), kind)}
	up, err := share.Receive(m.files, maxFile, src, func(tmp string, up share.Upload) error {
		if err := suits(tmp, kind, up); err != nil {
			return err
		}
		f.SHA256, f.Mime, f.Size = up.SHA, up.Mime, up.Size
		t, ok, err := m.seen(c, id)
		if err != nil {
			return err
		}
		if _, _, room := keep(t, f); ok && !room {
			return refused{wrongField("files")}
		}
		return nil
	})
	var no refused
	switch {
	case errors.As(err, &no):
		return no.answer, nil
	case errors.Is(err, share.ErrTooLarge):
		return fail(http.StatusRequestEntityTooLarge, "too-big"), nil
	case src.err != nil: // the sender stopped halfway
		return fail(http.StatusBadRequest, "bad-json"), nil
	case err != nil:
		return answer{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.load()
	if err != nil {
		return answer{}, err
	}
	t, ok := st.find(c, id)
	if !ok {
		return notFound, nil
	}
	f.SHA256, f.At = up.SHA, m.now()
	next, held, ok := keep(t, f)
	if !ok {
		return wrongField("files"), nil
	}
	if !same(t, next) {
		next = st.put(next)
	}
	status := http.StatusCreated
	if held {
		status = http.StatusOK
	}
	return thingIs(status, next), m.write(st)
}

// suits is rule 4 for a file on the disk; its error is a refused.
func suits(file, kind string, up share.Upload) error {
	sent := Sent{Kind: kind, Mime: up.Mime, Size: up.Size}
	var err error
	if sent.Width, sent.Height, err = sides(file, up.Mime); err != nil {
		return refused{fail(http.StatusUnsupportedMediaType, "kind")} // it only starts like a picture
	}
	switch code := Takes(sent); code {
	case "":
		return nil
	case "kind":
		return refused{fail(http.StatusUnsupportedMediaType, code)}
	default:
		return refused{fail(http.StatusRequestEntityTooLarge, code)}
	}
}

// fromReceipt are the fields a receipt may fill in.
var fromReceipt = []string{"warranty", "boughtOn", "price", "shop"}

// KeepShared puts a file that the hub holds already on a thing, as its receipt, with the fields the person accepted: both or
// neither (contract/share, "Send to"). It is a PATCH and a file in one, on the thing as it is now.
func (m *Module) KeepShared(c Caller, id string, k share.Kept, set map[string]any) error {
	if !MayOpen(c) {
		return share.Refuse("this device may not open Things")
	}
	for name := range set {
		if !slices.Contains(fromReceipt, name) {
			return share.Refuse("a receipt fills in warranty, boughtOn, price and shop only")
		}
	}
	if f := Valid("change", set); f != "" {
		return share.Refuse(f + " is not right")
	}
	full := filepath.Join(m.files, k.SHA)
	up, err := share.Look(full)
	if err != nil {
		return err
	}
	if err := suits(full, "receipt", up); err != nil {
		return share.Refuse("a thing takes a JPEG, a PNG or a PDF of at most 20 MB, and a picture of at most 4,096 pixels on a side")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.load()
	if err != nil {
		return err
	}
	t, ok := st.find(c, id)
	if !ok || t.Removed != nil {
		return share.Refuse("that thing is not there")
	}
	next, _ := Apply(t, set, m.now())
	next, _, ok = keep(next, File{SHA256: k.SHA, Kind: "receipt", Name: fileName(k.Name, "receipt"), Mime: up.Mime, Size: up.Size, At: m.now()})
	if !ok {
		return share.Refuse("that thing has 40 files already")
	}
	if !same(t, next) {
		st.put(next)
	}
	return m.write(st)
}

// source remembers that the sender, not the disk, was what failed.
type source struct {
	r   io.Reader
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

func (m *Module) seen(c Caller, id string) (Thing, bool, error) {
	st, err := m.load()
	if err != nil {
		return Thing{}, false, err
	}
	t, ok := st.find(c, id)
	return t, ok, nil
}

// fileName is rule 2's: cleaned and cut to 120; empty, it is the kind's name.
func fileName(sent, kind string) string {
	name := []rune(Clean(path.Base("/"+strings.ReplaceAll(sent, `\`, "/")), false))
	s := Clean(string(name[:min(len(name), 120)]), false)
	if s == "" || s == "/" {
		return strings.ToUpper(kind[:1]) + kind[1:]
	}
	return s
}

// sides reads a picture's width and height from its first bytes, without opening it.
func sides(file, mime string) (int, int, error) {
	config := map[string]func(io.Reader) (image.Config, error){"image/jpeg": jpeg.DecodeConfig, "image/png": png.DecodeConfig}[mime]
	if config == nil {
		return 0, 0, nil
	}
	f, err := os.Open(file)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	c, err := config(bufio.NewReader(f))
	return c.Width, c.Height, err
}

// getFile serves a file through a thing that names it, a removed one too.
func (m *Module) getFile(w http.ResponseWriter, r *http.Request, c Caller) (answer, error) {
	t, ok, err := m.seen(c, r.PathValue("id"))
	if err != nil {
		return answer{}, err
	}
	i := slices.IndexFunc(t.Files, func(f File) bool { return f.SHA256 == r.PathValue("sha256") })
	if !ok || i < 0 {
		return notFound, nil
	}
	f, folder := t.Files[i], m.files
	if r.URL.Query().Get("size") == "small" {
		if f.Mime == "application/pdf" {
			return notFound, nil
		}
		folder = m.small
		var disk *fs.PathError
		if err := m.makeSmall(f); errors.As(err, &disk) && !errors.Is(err, fs.ErrNotExist) {
			return answer{}, err
		} else if err != nil { // gone, or broken further on than its first bytes: asking again won't help
			log.Printf("things: no small picture of %s: %v", f.SHA256, err)
			return notFound, nil
		}
	}
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	if err := share.Serve(w, folder, f.SHA256, f.Name); err != nil {
		w.Header().Del("Cache-Control")
		if errors.Is(err, share.ErrNoFile) {
			return notFound, nil
		}
		return answer{}, err
	}
	return answer{}, nil
}

// makeSmall makes the small picture of f once and keeps it beside the files folder.
func (m *Module) makeSmall(f File) error {
	m.shrink.Lock()
	defer m.shrink.Unlock()
	final := filepath.Join(m.small, f.SHA256)
	if _, err := os.Stat(final); err == nil {
		return nil
	}
	src, err := os.Open(filepath.Join(m.files, f.SHA256))
	if err != nil {
		return err
	}
	defer src.Close()
	decode := jpeg.Decode
	if f.Mime == "image/png" {
		decode = png.Decode
	}
	img, err := decode(bufio.NewReader(src))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.small, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(m.small, "small-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = jpeg.Encode(tmp, shrunk(img), &jpeg.Options{Quality: 82})
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), final)
}

// shrunk is img with its long side at most smallSide: each pixel is the mean of those it covers, clear parts on white.
func shrunk(img image.Image) image.Image {
	b := img.Bounds()
	scale := max(1, float64(max(b.Dx(), b.Dy()))/smallSide)
	side := func(n int) int { return max(1, int(math.Round(float64(n)/scale))) }
	out := image.NewRGBA(image.Rect(0, 0, side(b.Dx()), side(b.Dy())))
	w, h := out.Rect.Dx(), out.Rect.Dy()
	at := func(x, y int) color.RGBA64 { return color.RGBA64Model.Convert(img.At(x, y)).(color.RGBA64) }
	if fast, ok := img.(image.RGBA64Image); ok { // every picture Go decodes: no allocation a pixel
		at = fast.RGBA64At
	}
	for y := range h {
		y0, y1 := b.Min.Y+y*b.Dy()/h, b.Min.Y+(y+1)*b.Dy()/h
		for x := range w {
			x0, x1 := b.Min.X+x*b.Dx()/w, b.Min.X+(x+1)*b.Dx()/w
			var red, green, blue uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					p := at(sx, sy)
					white := uint64(0xffff - p.A)
					red, green, blue = red+uint64(p.R)+white, green+uint64(p.G)+white, blue+uint64(p.B)+white
				}
			}
			n := uint64((y1-y0)*(x1-x0)) * 257
			out.SetRGBA(x, y, color.RGBA{uint8(red / n), uint8(green / n), uint8(blue / n), 255})
		}
	}
	return out
}
