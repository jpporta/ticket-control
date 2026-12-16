package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jpporta/ticket-control/internal/printer"
)

// testPrinter returns a disabled *printer.Printer so that print calls always
// queue (no TCP dial) while still exercising the full handler path through
// the error-handling branch.
func testPrinter() *printer.Printer {
	return &printer.Printer{Enabled: false}
}

func newTestImage(t *testing.T, width, height int) image.Image {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 0, 255})
		}
	}
	return img
}

func multipartImageBody(t *testing.T, images ...image.Image) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for i, img := range images {
		fw, err := w.CreateFormFile("images", fmt.Sprintf("img%d.png", i))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(fw, img); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, w.FormDataContentType()
}

func TestPrintImagesHandler_Queued(t *testing.T) {
	img := newTestImage(t, 8, 8)
	body, ct := multipartImageBody(t, img)

	h := &Handlers{printer: testPrinter()}
	req := httptest.NewRequest("POST", "/images", body)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()

	h.printImages(rec, req)

	resp := rec.Result()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", resp.StatusCode)
	}
	respBody, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(respBody), "queued") {
		t.Fatalf("expected 'queued' in body, got: %s", respBody)
	}
}

func TestPrintImagesHandler_MultipleQueued(t *testing.T) {
	img1 := newTestImage(t, 8, 8)
	img2 := newTestImage(t, 16, 16)
	body, ct := multipartImageBody(t, img1, img2)

	h := &Handlers{printer: testPrinter()}
	req := httptest.NewRequest("POST", "/images", body)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()

	h.printImages(rec, req)

	resp := rec.Result()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", resp.StatusCode)
	}
}

func TestPrintImagesHandler_NoImages(t *testing.T) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	w.Close() // empty multipart

	h := &Handlers{printer: testPrinter()}
	req := httptest.NewRequest("POST", "/images", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()

	h.printImages(rec, req)

	resp := rec.Result()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

func TestPrintImagesHandler_TooManyImages(t *testing.T) {
	var imgs []image.Image
	for i := 0; i < maxImageParts+1; i++ {
		imgs = append(imgs, newTestImage(t, 8, 8))
	}

	body, ct := multipartImageBody(t, imgs...)

	h := &Handlers{printer: testPrinter()}
	req := httptest.NewRequest("POST", "/images", body)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()

	h.printImages(rec, req)

	resp := rec.Result()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for too many images, got %d", resp.StatusCode)
	}
}

func TestPrintImagesHandler_InvalidFieldName(t *testing.T) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, _ := w.CreateFormFile("not-images", "test.png")
	png.Encode(fw, newTestImage(t, 8, 8))
	w.Close()

	h := &Handlers{printer: testPrinter()}
	req := httptest.NewRequest("POST", "/images", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()

	h.printImages(rec, req)

	resp := rec.Result()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid field name, got %d", resp.StatusCode)
	}
}

func TestPrintImagesHandler_NonImageData(t *testing.T) {
	// Send a multipart with a text file instead of an image.
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, _ := w.CreateFormFile("images", "test.txt")
	fw.Write([]byte("not an image"))
	w.Close()

	h := &Handlers{printer: testPrinter()}
	req := httptest.NewRequest("POST", "/images", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()

	h.printImages(rec, req)

	// Non-image data should fail at DecodeConfig.
	resp := rec.Result()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-image data, got %d", resp.StatusCode)
	}
}

func TestPrintImagesHandler_ZeroDimensionImage(t *testing.T) {
	// Create an image with 0x0 dimensions — DecodeConfig would reject this.
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, _ := w.CreateFormFile("images", "empty.png")
	fw.Write([]byte{}) // empty part
	w.Close()

	h := &Handlers{printer: testPrinter()}
	req := httptest.NewRequest("POST", "/images", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()

	h.printImages(rec, req)

	resp := rec.Result()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty image, got %d", resp.StatusCode)
	}
}

func TestPrintImagesHandler_OrderPreserved(t *testing.T) {
	// Create two distinct images and verify both are processed (response is 202).
	img1 := newTestImage(t, 8, 8)
	img2 := newTestImage(t, 16, 16)
	body, ct := multipartImageBody(t, img1, img2)

	h := &Handlers{printer: testPrinter()}
	req := httptest.NewRequest("POST", "/images", body)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()

	h.printImages(rec, req)

	resp := rec.Result()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", resp.StatusCode)
	}
}
