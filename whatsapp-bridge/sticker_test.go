package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestMakeSticker(t *testing.T) {
	if findFFTool("ffmpeg") == "" {
		t.Skip("sem ffmpeg")
	}
	dir := t.TempDir()
	// Noise is the worst case for size: the quality steps must bring it under the limit.
	img := image.NewNRGBA(image.Rect(0, 0, 900, 500))
	for i := range img.Pix {
		img.Pix[i] = uint8(rand.Intn(256))
	}
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255 // opaque
	}
	still := filepath.Join(dir, "a.png")
	f, _ := os.Create(still)
	png.Encode(f, img)
	f.Close()
	data, info, err := makeSticker(still)
	if err != nil || info != (webpInfo{512, 512, false}) || len(data) > maxStickerStill {
		t.Fatalf("still: %v %+v %d", err, info, len(data))
	}
	ready := filepath.Join(dir, "ready.webp")
	os.WriteFile(ready, data, 0o644)
	if again, _, err := makeSticker(ready); err != nil || string(again) != string(data) {
		t.Errorf("a ready sticker must go untouched: %v", err)
	}

	g := &gif.GIF{}
	for i := 0; i < 6; i++ {
		p := image.NewPaletted(image.Rect(0, 0, 100, 100), color.Palette{color.Transparent, color.RGBA{255, 0, 0, 255}})
		for x := 0; x < 100; x++ {
			p.SetColorIndex(x, i*10, 1)
		}
		g.Image, g.Delay, g.Disposal = append(g.Image, p), append(g.Delay, 20), append(g.Disposal, gif.DisposalBackground)
	}
	anim := filepath.Join(dir, "a.gif")
	f, _ = os.Create(anim)
	gif.EncodeAll(f, g)
	f.Close()
	data, info, err = makeSticker(anim)
	if err != nil || info != (webpInfo{512, 512, true}) || len(data) > maxStickerAnimated {
		t.Fatalf("animated: %v %+v %d", err, info, len(data))
	}

	bad := filepath.Join(dir, "a.pdf")
	os.WriteFile(bad, []byte("x"), 0o644)
	if _, _, err := makeSticker(bad); err == nil {
		t.Error("a pdf must be refused")
	}
}

func TestReceivedSticker(t *testing.T) {
	kind, name, url, _, _, _, size := extractMediaInfo(&waProto.Message{StickerMessage: &waProto.StickerMessage{
		URL: proto.String("https://web.whatsapp.net"), DirectPath: proto.String("/v/t62.15575-24/x.enc?ccb=1"), FileLength: proto.Uint64(7)}})
	if kind != "sticker" || filepath.Ext(name) != ".webp" || url != "https://mmg.whatsapp.net/v/t62.15575-24/x.enc?ccb=1" || size != 7 {
		t.Errorf("%s %s %s %d", kind, name, url, size)
	}
}

func TestStickerSound(t *testing.T) {
	ffmpeg := findFFTool("ffmpeg")
	if ffmpeg == "" {
		t.Skip("sem ffmpeg")
	}
	video := filepath.Join(t.TempDir(), "v.mp4")
	if out, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=d=8:s=320x240:r=10", "-f", "lavfi", "-i", "sine=d=8", "-c:v", "libx264", "-c:a", "aac", video).CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	if _, secs, err := makeStickerSound(video, true); err != nil || secs < 6 || secs > 7 {
		t.Errorf("same file must be cut with the animation: %d %v", secs, err)
	}
	if _, secs, err := makeStickerSound(video, false); err != nil || secs < 8 || secs > 9 {
		t.Errorf("another file goes whole: %d %v", secs, err)
	}
	if _, _, err := makeStickerSound(filepath.Join(t.TempDir(), "x.mp3"), false); err == nil {
		t.Error("missing file must fail")
	}

	plain := &waProto.Message{StickerMessage: &waProto.StickerMessage{}}
	if wrapSoundSticker(plain) != plain {
		t.Error("a silent sticker must not be wrapped")
	}
	msg := &waProto.Message{StickerMessage: &waProto.StickerMessage{DirectPath: proto.String("/x"), Audio: &waE2E.StickerMessage_AudioMessage{AudioMessage: &waProto.AudioMessage{}}}}
	got := events.UnwrapMessage(wrapSoundSticker(msg))
	if kind, _, _, _, _, _, _ := extractMediaInfo(got); kind != "sticker" || extractTextContent(got) != "[figurinha com som]" {
		t.Errorf("received sound sticker: %s %q", kind, extractTextContent(got))
	}
}

func TestUniqueWebP(t *testing.T) {
	ffmpeg := findFFTool("ffmpeg")
	if ffmpeg == "" {
		t.Skip("sem ffmpeg")
	}
	for name, src := range map[string]string{"s.png": "testsrc=s=300x200", "a.gif": "testsrc=d=1:s=300x200:r=5"} {
		path := filepath.Join(t.TempDir(), name)
		args := []string{"-v", "error", "-f", "lavfi", "-i", src}
		if name == "s.png" {
			args = append(args, "-frames:v", "1")
		}
		if out, err := exec.Command(ffmpeg, append(args, path)...).CombinedOutput(); err != nil {
			t.Skip(string(out))
		}
		data, info, err := makeSticker(path)
		if err != nil {
			t.Fatal(err)
		}
		a, b := uniqueWebP(data), uniqueWebP(data)
		if bytes.Equal(a, b) || bytes.Equal(a, data) {
			t.Errorf("%s: each copy must be different", name)
		}
		if got, ok := parseWebP(a); !ok || got != info {
			t.Errorf("%s: %+v, want %+v", name, got, info)
		}
		if int(binary.LittleEndian.Uint32(a[4:]))+8 != len(a) {
			t.Errorf("%s: wrong RIFF size", name)
		}
		if !info.animated { // this ffmpeg may not decode animated WebP
			out := filepath.Join(t.TempDir(), "u.webp")
			if err := os.WriteFile(out, a, 0o600); err != nil {
				t.Fatal(err)
			}
			if msg, err := exec.Command(ffmpeg, "-v", "error", "-i", out, "-f", "null", "-").CombinedOutput(); err != nil {
				t.Errorf("%s does not decode: %v %s", name, err, msg)
			}
		}
	}
}
