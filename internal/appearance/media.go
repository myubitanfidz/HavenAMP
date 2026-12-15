package appearance

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// DetectedMedia mendeskripsikan tipe media hasil inspeksi magic bytes.
type DetectedMedia struct {
	Mode        string
	Ext         string
	ContentType string
}

var allowedMP4Brands = map[string]bool{
	"isom": true,
	"iso2": true,
	"iso3": true,
	"iso4": true,
	"iso5": true,
	"iso6": true,
	"mp41": true,
	"mp42": true,
	"mp71": true,
	"avc1": true,
	"M4V ": true,
	"m4v ": true,
	"MSNV": true,
	"dash": true,
	"f4v ": true,
	"av01": true,
	"3gp4": true,
	"3gp5": true,
	"3gp6": true,
	"3gp7": true,
	"3g2a": true,
	"mp4v": true,
}

var allowedExtContentTypes = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
	".gif":  "image/gif",
	".mp4":  "video/mp4",
	".webm": "video/webm",
}

// DetectMediaMagic memeriksa header biner aktual untuk menentukan jenis gambar/video yang didukung.
func DetectMediaMagic(header []byte) (DetectedMedia, error) {
	if len(header) == 0 {
		return DetectedMedia{}, errors.New("berkas media kosong atau tidak dapat dibaca")
	}

	if len(header) >= 3 && header[0] == 0xFF && header[1] == 0xD8 && header[2] == 0xFF {
		return DetectedMedia{Mode: ModeImage, Ext: ".jpg", ContentType: "image/jpeg"}, nil
	}

	if len(header) >= 8 && bytes.Equal(header[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}) {
		return DetectedMedia{Mode: ModeImage, Ext: ".png", ContentType: "image/png"}, nil
	}

	if len(header) >= 6 && (bytes.Equal(header[:6], []byte("GIF87a")) || bytes.Equal(header[:6], []byte("GIF89a"))) {
		return DetectedMedia{Mode: ModeImage, Ext: ".gif", ContentType: "image/gif"}, nil
	}

	if len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WEBP")) {
		return DetectedMedia{Mode: ModeImage, Ext: ".webp", ContentType: "image/webp"}, nil
	}

	if len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")) {
		boxSize := binary.BigEndian.Uint32(header[0:4])
		if (boxSize == 0 || boxSize == 1 || boxSize >= 12) && allowedMP4Brands[string(header[8:12])] {
			return DetectedMedia{Mode: ModeVideo, Ext: ".mp4", ContentType: "video/mp4"}, nil
		}
	}

	if len(header) >= 4 && bytes.Equal(header[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}) && bytes.Contains(header, []byte("webm")) {
		return DetectedMedia{Mode: ModeVideo, Ext: ".webm", ContentType: "video/webm"}, nil
	}

	return DetectedMedia{}, errors.New("format berkas tidak didukung atau korup (gunakan JPG, PNG, WebP, GIF, MP4, atau WebM yang valid)")
}

// ValidateSourceMediaFile memvalidasi berkas sumber di disk menggunakan magic bytes aktual.
func ValidateSourceMediaFile(srcPath string) (DetectedMedia, int64, error) {
	trimmed := strings.TrimSpace(srcPath)
	if trimmed == "" {
		return DetectedMedia{}, 0, errors.New("path berkas media tidak boleh kosong")
	}

	f, err := os.Open(trimmed)
	if err != nil {
		return DetectedMedia{}, 0, fmt.Errorf("gagal membuka berkas media: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return DetectedMedia{}, 0, fmt.Errorf("gagal memeriksa info berkas media: %w", err)
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return DetectedMedia{}, 0, errors.New("sumber media harus berupa berkas reguler")
	}
	if info.Size() <= 0 {
		return DetectedMedia{}, 0, errors.New("berkas media kosong")
	}

	var buf [4096]byte
	n, err := io.ReadFull(f, buf[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return DetectedMedia{}, 0, fmt.Errorf("gagal membaca header berkas media: %w", err)
	}

	detected, err := DetectMediaMagic(buf[:n])
	if err != nil {
		return DetectedMedia{}, 0, err
	}
	return detected, info.Size(), nil
}

// IsSafeFileName memastikan nama berkas latar aman (tanpa traversal, pemisah folder, atau karakter kontrol).
func IsSafeFileName(name string) bool {
	if name == "" || strings.Contains(name, "..") {
		return false
	}
	if strings.ContainsAny(name, `/\:`) {
		return false
	}
	if filepath.Base(name) != name {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c < 0x20 || c == 0x7f {
			return false
		}
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	ext := strings.ToLower(filepath.Ext(name))
	_, ok := allowedExtContentTypes[ext]
	return ok
}

// ContentTypeForFileName mengembalikan MIME type berdasarkan ekstensi berkas latar tervalidasi.
func ContentTypeForFileName(name string) string {
	if !IsSafeFileName(name) {
		return ""
	}
	return allowedExtContentTypes[strings.ToLower(filepath.Ext(name))]
}
