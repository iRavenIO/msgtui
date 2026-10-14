package core

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

func TestAStrippedPreviewIsAJPEGAgain(t *testing.T) {
	// a stripped preview is the scan of a JPEG made with the standard
	// tables, after 1, the height and the width
	var buf bytes.Buffer
	jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 40, 30)), &jpeg.Options{Quality: 30})
	full := buf.Bytes()
	sos := bytes.Index(full, []byte{0xff, 0xda})
	scan := full[sos+2+(int(full[sos+2])<<8|int(full[sos+3])) : len(full)-2]
	stripped := append([]byte{1, 30, 40}, scan...)

	img, err := jpeg.Decode(bytes.NewReader(StrippedJPEG(stripped)))
	if err != nil || img.Bounds().Dx() != 40 || img.Bounds().Dy() != 30 {
		t.Fatalf("decodes at its size: %v %v", err, img)
	}
	if got := StrippedJPEG(full); !bytes.Equal(got, full) {
		t.Error("a JPEG stays as it is")
	}
	if StrippedJPEG(nil) != nil {
		t.Error("nothing stays nothing")
	}
}
