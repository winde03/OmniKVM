package window

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxFrame   = 6 << 20
	maxDim     = 8192
	maxControl = 32 << 10
)

var errInvalid = errors.New("无效的窗口共享数据")

// The connection is already bound to a paired KVM session. The initial
// serial must also match a local, outstanding drop request from this peer.
type Hello struct {
	Serial int64
	Title  string
}

func Caption(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if s == "" {
		return "Windows 应用"
	}
	if r := []rune(s); len(r) > 128 {
		return string(r[:127]) + "…"
	}
	return s
}

func WriteHello(w io.Writer, h Hello) error {
	h.Title = Caption(h.Title)
	return writeJSON(w, h)
}
func ReadHello(r io.Reader) (Hello, error) {
	var h Hello
	if err := readJSON(r, &h); err != nil {
		return h, err
	}
	if h.Serial <= 0 || h.Title != Caption(h.Title) {
		return Hello{}, errInvalid
	}
	return h, nil
}

type header struct {
	StreamInfo
	Width, Height int
	Revision      uint64
	Status        string
	Hint          string `json:",omitempty"`
	Size          int
}

func (h header) valid() bool {
	if !h.StreamInfo.valid(h.Width, h.Height) {
		return false
	}
	if h.Status != "" {
		return h.StreamInfo == (StreamInfo{}) && h.Hint == "" && h.Size == 0 && len(h.Status) <= 512 && h.Status == Caption(h.Status)
	}
	if h.Hint != "" && (len(h.Hint) > 512 || h.Hint != Caption(h.Hint)) {
		return false
	}
	return h.Revision > 0 && h.Width > 0 && h.Height > 0 && h.Width <= 16384 && h.Height <= 16384 && h.Size > 0 && h.Size <= MaxFrame
}

func WriteFrame(w io.Writer, f Frame) error {
	h := header{StreamInfo: f.StreamInfo, Width: f.Width, Height: f.Height, Revision: f.Revision, Status: f.Status, Hint: f.Hint, Size: len(f.Image)}
	// JPEG/PNG dimensions are always derived locally from the image.
	if h.Codec == "" && h.Status == "" {
		h.EncWidth, h.EncHeight = 0, 0
	}
	if !h.valid() {
		return errInvalid
	}
	if err := writeJSON(w, h); err != nil {
		return err
	}
	if h.Size == 0 || h.Stamp != 0 {
		return nil
	}
	return write(w, f.Image)
}
func ReadFrame(r io.Reader) (Frame, error) { return ReadStream(r, false, nil) }

// ReadStream enables the video extension only on a negotiated session.
// A missing datagram leaves the next TLS header intact.
func ReadStream(r io.Reader, video bool, media func(uint32, int) ([]byte, error)) (Frame, error) {
	var h header
	if err := readJSON(r, &h); err != nil {
		return Frame{}, err
	}
	if !h.valid() {
		return Frame{}, errInvalid
	}
	if h.Status != "" {
		return Frame{Status: h.Status}, nil
	}
	if h.Codec != "" {
		if !video {
			return Frame{}, errInvalid
		}
		var data []byte
		var err error
		if h.Stamp != 0 {
			if media == nil {
				return Frame{}, errInvalid
			}
			data, err = media(h.Stamp, h.Size)
		} else {
			data = make([]byte, h.Size)
			_, err = io.ReadFull(r, data)
		}
		if err != nil {
			return Frame{}, err
		}
		if len(data) != h.Size || len(data) < 4 || data[0] != 0 || data[1] != 0 || !(data[2] == 1 || data[2] == 0 && data[3] == 1) {
			return Frame{}, errInvalid
		}
		return Frame{StreamInfo: h.StreamInfo, Image: data, Width: h.Width, Height: h.Height, Revision: h.Revision, Hint: h.Hint}, nil
	}
	data := make([]byte, h.Size)
	if _, err := io.ReadFull(r, data); err != nil {
		return Frame{}, err
	}
	var config image.Config
	var err error
	if bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		config, err = png.DecodeConfig(bytes.NewReader(data))
	} else {
		config, err = jpeg.DecodeConfig(bytes.NewReader(data))
	}
	if err != nil || config.Width <= 0 || config.Height <= 0 || config.Width > min(h.Width, maxDim) || config.Height > min(h.Height, maxDim) || config.Width*config.Height > 1<<24 {
		return Frame{}, errInvalid
	}
	h.EncWidth, h.EncHeight = config.Width, config.Height
	return Frame{StreamInfo: h.StreamInfo, Image: data, Width: h.Width, Height: h.Height, Revision: h.Revision, Hint: h.Hint}, nil
}

func (i Input) Valid() bool {
	if i.Game && (i.Kind != "down" || i.Mods != 0) {
		return false
	}
	if i.IsGameKey() {
		return i.Revision != 0 && GameKey(i.Code) &&
			i == (Input{Kind: i.Kind, Code: i.Code, Revision: i.Revision})
	}
	if i.Kind == "video-port" {
		return i.Code >= 1024 && i.Code <= 65535 && i == (Input{Kind: i.Kind, Code: i.Code})
	}
	if i.Kind == "video-ack" || i.Kind == "video-lost" || i.Kind == "video-error" {
		return i == (Input{Kind: i.Kind})
	}
	if i.Kind == "ack" {
		return i == (Input{Kind: "ack"})
	}
	if i.Kind == "release" || i.Kind == "close" {
		return true
	}
	if i.Revision == 0 || i.Mods < 0 || i.Mods > 7 || i.X < 0 || i.Y < 0 || i.X >= 16384 || i.Y >= 16384 || i.DX < -32767 || i.DX > 32767 || i.DY < -32767 || i.DY > 32767 {
		return false
	}
	if i.Kind != "text" && i.Text != "" {
		return false
	}
	switch i.Kind {
	case "click", "down", "up", "drag", "hover":
		return i.Code == 0 || i.Code == 1
	case "wheel":
		return i.DX != 0 || i.DY != 0
	case "text":
		return len(i.Text) > 0 && len(i.Text) <= 4096 && utf8.ValidString(i.Text) && strings.IndexFunc(i.Text, unicode.IsControl) < 0
	case "key":
		switch i.Code {
		case 36, 48, 51, 53, 76, 115, 116, 117, 119, 121, 123, 124, 125, 126:
			return i.Mods&4 == 0 && !(i.Code == 53 && i.Mods&2 != 0)
		case 0, 1, 3, 6, 7, 8, 9, 11, 13, 15, 16, 17, 31, 32, 34, 35, 37, 45:
			return i.Mods&6 == 2
		}
	}
	return false
}

func WriteInput(w io.Writer, i Input) error {
	if !i.Valid() {
		return errInvalid
	}
	return writeJSON(w, i)
}
func ReadInput(r io.Reader) (Input, error) {
	var i Input
	if err := readJSON(r, &i); err != nil {
		return i, err
	}
	if !i.Valid() {
		return Input{}, errInvalid
	}
	return i, nil
}
func write(w io.Writer, b []byte) error {
	n, err := w.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}
func writeJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > maxControl {
		return errInvalid
	}
	raw := make([]byte, len(b)+4)
	binary.BigEndian.PutUint32(raw, uint32(len(b)))
	copy(raw[4:], b)
	return write(w, raw)
}
func readJSON(r io.Reader, v any) error {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(b[:])
	if size < 2 || size > maxControl {
		return errInvalid
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	if !utf8.Valid(data) {
		return errInvalid
	}
	return json.Unmarshal(data, v)
}
