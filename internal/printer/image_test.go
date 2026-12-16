package printer

import (
	"image"
	"image/color"
	"net"
	"testing"
)

func TestPrepareImageFitsPrinterAndAlignsRaster(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1200, 1000))
	img.Set(0, 0, color.Black)
	got := PrepareImage(img).Bounds()
	if got.Dx() != 576 || got.Dy() != 480 {
		t.Fatalf("prepared image bounds = %v, want 576x480", got)
	}
}

func TestPrintImagesEmptySlice(t *testing.T) {
	p := &Printer{Enabled: true}
	if err := p.PrintImages(nil); err != nil {
		t.Fatalf("PrintImages(nil): %v", err)
	}
	if err := p.PrintImages([]image.Image{}); err != nil {
		t.Fatalf("PrintImages([]): %v", err)
	}
}

func TestPrintImagesDisabled(t *testing.T) {
	p := &Printer{Enabled: false, queue: nil}
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	err := p.PrintImages([]image.Image{img})
	if err == nil {
		t.Fatal("expected error for disabled printer")
	}
	if !isPrinterOffline(err) {
		t.Fatalf("expected ErrPrinterOffline, got %v", err)
	}
	if len(p.queue) != 1 {
		t.Fatalf("expected 1 queued job, got %d", len(p.queue))
	}
}

func TestPrintImagesSingleEnabled(t *testing.T) {
	// Start a local TCP server that accepts one connection and discards data.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().(*net.TCPAddr)

	// Accept in background and discard data.
	done := make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			t.Logf("accept: %v", err)
			return
		}
		// Read until EOF to drain the connection.
		buf := make([]byte, 65536)
		for {
			if _, err := conn.Read(buf); err != nil {
				break
			}
		}
		conn.Close()
		close(done)
	}()

	p := &Printer{
		IP:      addr.IP.String(),
		Port:    addr.Port,
		Enabled: true,
	}
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	if err := p.PrintImages([]image.Image{img}); err != nil {
		t.Fatalf("PrintImages single: %v", err)
	}
	<-done // Wait for background reader to finish.
}

func TestPrintImagesMultipleEnabled(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().(*net.TCPAddr)

	done := make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			t.Logf("accept: %v", err)
			return
		}
		buf := make([]byte, 65536)
		for {
			if _, err := conn.Read(buf); err != nil {
				break
			}
		}
		conn.Close()
		close(done)
	}()

	p := &Printer{
		IP:      addr.IP.String(),
		Port:    addr.Port,
		Enabled: true,
	}
	img1 := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img2 := image.NewRGBA(image.Rect(0, 0, 16, 16))
	if err := p.PrintImages([]image.Image{img1, img2}); err != nil {
		t.Fatalf("PrintImages multiple: %v", err)
	}
	<-done
}

func TestPrintImageDelegatesToPrintImages(t *testing.T) {
	p := &Printer{Enabled: false, queue: nil}
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	err := p.PrintImage(img)
	if err == nil {
		t.Fatal("expected error for disabled printer")
	}
	if len(p.queue) != 1 {
		t.Fatalf("expected 1 queued job via PrintImage, got %d", len(p.queue))
	}
}

func isPrinterOffline(err error) bool {
	return err != nil && err.Error() != "" && (err.Error() == ErrPrinterOffline.Error() ||
		len(err.Error()) > len(ErrPrinterOffline.Error()) &&
			err.Error()[:len(ErrPrinterOffline.Error())] == ErrPrinterOffline.Error())
}
