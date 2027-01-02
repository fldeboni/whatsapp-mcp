package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

// Stickers ("figurinhas") are 512x512 WebP files with a transparent background. Any picture (png, jpg, webp) becomes a
// still sticker and a gif or short video an animated one; ffmpeg does the conversion. A WebP that already fits goes as is.

const (
	stickerSide        = 512
	maxStickerStill    = 100 << 10 // WhatsApp's own limits for sticker packs
	maxStickerAnimated = 500 << 10
	maxStickerSeconds  = 6
	maxSoundSeconds    = 30 // WhatsApp Web's limits for sticker sounds
	maxSoundBytes      = 1_000_000
)

type webpInfo struct {
	width, height int
	animated      bool
}

// parseWebP reads size and animation from the first chunk of a WebP file.
func parseWebP(b []byte) (webpInfo, bool) {
	if len(b) < 30 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return webpInfo{}, false
	}
	switch string(b[12:16]) {
	case "VP8X":
		u24 := func(p []byte) int { return int(p[0]) | int(p[1])<<8 | int(p[2])<<16 }
		return webpInfo{u24(b[24:]) + 1, u24(b[27:]) + 1, b[20]&0x02 != 0}, true
	case "VP8L":
		v := binary.LittleEndian.Uint32(b[21:])
		return webpInfo{int(v&0x3FFF) + 1, int(v>>14&0x3FFF) + 1, false}, true
	case "VP8 ":
		return webpInfo{int(binary.LittleEndian.Uint16(b[26:]) & 0x3FFF), int(binary.LittleEndian.Uint16(b[28:]) & 0x3FFF), false}, true
	}
	return webpInfo{}, false
}

func (w webpInfo) limit() int {
	if w.animated {
		return maxStickerAnimated
	}
	return maxStickerStill
}

// makeSticker returns the WebP to send. The picture is fitted inside the square, never cropped or stretched.
func makeSticker(path string) ([]byte, webpInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, webpInfo{}, err
	}
	if info, ok := parseWebP(data); ok {
		if info.width == stickerSide && info.height == stickerSide && len(data) <= info.limit() {
			return data, info, nil
		}
		if info.animated {
			return nil, webpInfo{}, fmt.Errorf("este .webp animado precisa ter 512x512 e até 500 KB; mande o gif ou vídeo original que eu converto")
		}
	}
	animated := false
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp":
	case ".gif", ".mp4", ".mov", ".m4v", ".webm", ".mkv", ".3gp", ".avi":
		animated = true
	default:
		return nil, webpInfo{}, fmt.Errorf("figurinha precisa ser imagem (png, jpg, webp), gif ou vídeo curto")
	}
	ffmpeg := findFFTool("ffmpeg")
	if ffmpeg == "" {
		return nil, webpInfo{}, fmt.Errorf("para criar figurinha é preciso ter o ffmpeg instalado (ou mandar um .webp 512x512 pronto)")
	}
	dir, err := os.MkdirTemp("", "sticker")
	if err != nil {
		return nil, webpInfo{}, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "s.webp")
	fit := fmt.Sprintf("scale=%[1]d:%[1]d:force_original_aspect_ratio=decrease:flags=lanczos,format=rgba,pad=%[1]d:%[1]d:(ow-iw)/2:(oh-ih)/2:color=0x00000000", stickerSide)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, step := range []struct{ quality, fps int }{{90, 15}, {75, 15}, {55, 12}, {35, 10}, {15, 8}} {
		args := []string{"-v", "error", "-y", "-i", path}
		if animated {
			args = append(args, "-t", strconv.Itoa(maxStickerSeconds), "-vf", fmt.Sprintf("fps=%d,%s", step.fps, fit), "-c:v", "libwebp_anim", "-loop", "0")
		} else {
			args = append(args, "-frames:v", "1", "-vf", fit, "-c:v", "libwebp")
		}
		args = append(args, "-an", "-quality", strconv.Itoa(step.quality), "-compression_level", "4", out)
		if msg, err := exec.CommandContext(ctx, ffmpeg, args...).CombinedOutput(); err != nil {
			return nil, webpInfo{}, fmt.Errorf("ffmpeg não conseguiu criar a figurinha: %v %s", err, bytes.TrimSpace(msg))
		}
		if data, err = os.ReadFile(out); err != nil {
			return nil, webpInfo{}, err
		}
		if info, ok := parseWebP(data); ok && len(data) <= info.limit() {
			return data, info, nil
		}
	}
	return nil, webpInfo{}, fmt.Errorf("a figurinha ficou grande demais mesmo comprimida; use uma imagem mais simples ou um vídeo mais curto")
}

// uniqueWebP returns a copy of a sticker with different bytes and the same picture. WhatsApp on the phone identifies a
// sticker by its file hash: when the picture repeats one sent before, the sound of the new message does not play
// (confirmed on a phone in Jan 2027). Animations get a random canvas background color, which viewers ignore; still
// pictures get an extra chunk at the end, which decoders skip.
func uniqueWebP(data []byte) []byte {
	out := bytes.Clone(data)
	id := make([]byte, 8)
	rand.Read(id)
	for p := 12; p+8 <= len(out); {
		size := int(binary.LittleEndian.Uint32(out[p+4:]))
		if string(out[p:p+4]) == "ANIM" && size >= 6 && p+12 <= len(out) {
			copy(out[p+8:p+11], id)
			return out
		}
		p += 8 + size + size&1
	}
	out = append(out, 'U', 'N', 'I', 'Q', 8, 0, 0, 0)
	out = append(out, id...)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	return out
}

// makeStickerSound converts the audio (or the audio track of a video) to what WhatsApp expects in a sticker. When it
// comes from the same file as the picture, it is cut at the same point as the animation.
func makeStickerSound(path string, sameFile bool) ([]byte, uint32, error) {
	ffmpeg := findFFTool("ffmpeg")
	if ffmpeg == "" {
		return nil, 0, fmt.Errorf("para colocar som na figurinha é preciso ter o ffmpeg instalado")
	}
	if !fileExists(path) {
		return nil, 0, fmt.Errorf("arquivo de som não encontrado: %s", path)
	}
	dir, err := os.MkdirTemp("", "stickersound")
	if err != nil {
		return nil, 0, err
	}
	defer os.RemoveAll(dir)
	out, limit := filepath.Join(dir, "s.ogg"), maxSoundSeconds
	if sameFile {
		limit = maxStickerSeconds
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if msg, err := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-y", "-i", path, "-t", strconv.Itoa(limit), "-vn", "-map_metadata", "-1",
		"-ac", "1", "-ar", "48000", "-c:a", "libopus", "-b:a", "64k", out).CombinedOutput(); err != nil {
		return nil, 0, fmt.Errorf("não consegui tirar o som de %s (o arquivo tem áudio?): %s", filepath.Base(path), bytes.TrimSpace(msg))
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return nil, 0, err
	}
	if len(data) > maxSoundBytes {
		return nil, 0, fmt.Errorf("o som ficou maior que 1 MB")
	}
	seconds, _, err := analyzeOggOpus(data)
	return data, max(1, seconds), err
}

func stickerSound(up whatsmeow.UploadResponse, seconds uint32) *waE2E.StickerMessage_AudioMessage {
	return &waE2E.StickerMessage_AudioMessage{AudioMessage: &waProto.AudioMessage{
		URL:               &up.URL,
		DirectPath:        &up.DirectPath,
		MediaKey:          up.MediaKey,
		FileEncSHA256:     up.FileEncSHA256,
		FileSHA256:        up.FileSHA256,
		FileLength:        &up.FileLength,
		Mimetype:          proto.String("audio/ogg; codecs=opus"),
		Seconds:           proto.Uint32(seconds),
		PTT:               proto.Bool(false),
		MediaKeyTimestamp: proto.Int64(time.Now().Unix()),
	}}
}

// wrapSoundSticker puts a sticker with sound in the envelope WhatsApp uses for it; any other message is returned as is.
func wrapSoundSticker(msg *waProto.Message) *waProto.Message {
	if msg.GetStickerMessage().GetAudioMessage() == nil {
		return msg
	}
	return &waProto.Message{AudioStickerMessage: &waProto.FutureProofMessage{Message: msg}}
}

func stickerMessage(up whatsmeow.UploadResponse, info webpInfo, ctx *waProto.ContextInfo) *waProto.StickerMessage {
	return &waProto.StickerMessage{
		URL:               &up.URL,
		DirectPath:        &up.DirectPath,
		MediaKey:          up.MediaKey,
		FileEncSHA256:     up.FileEncSHA256,
		FileSHA256:        up.FileSHA256,
		FileLength:        &up.FileLength,
		Mimetype:          proto.String("image/webp"),
		Width:             proto.Uint32(uint32(info.width)),
		Height:            proto.Uint32(uint32(info.height)),
		IsAnimated:        proto.Bool(info.animated),
		MediaKeyTimestamp: proto.Int64(time.Now().Unix()),
		StickerSentTS:     proto.Int64(time.Now().UnixMilli()),
		ContextInfo:       ctx,
	}
}

// stickerSource gives the download URL and file name of a received sticker. Some clients fill URL with a placeholder,
// so the address is built from the direct path. Lottie stickers are not WebP: they come as a .was file.
func stickerSource(st *waProto.StickerMessage) (url, filename string) {
	url, ext := st.GetURL(), ".webp"
	if p := st.GetDirectPath(); p != "" {
		url = "https://mmg.whatsapp.net" + p
	}
	if st.GetIsLottie() || strings.Contains(st.GetMimetype(), "was") {
		ext = ".was"
	}
	return url, "sticker_" + time.Now().Format("20060102_150405") + ext
}
