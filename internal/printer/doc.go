package printer

import (
	"fmt"
	"image"
	"log/slog"

	"github.com/jpporta/ticket-control/internal/printer/render"
)

// PrintImage prints a single image and cuts the paper.
// It delegates to PrintImages so that the connection lifecycle lives in one place.
func (p *Printer) PrintImage(img image.Image) error {
	return p.PrintImages([]image.Image{img})
}

// PrintImages prints multiple images sequentially over a single printer
// connection, cutting between each one. All images are prepared before the
// dial, so the connection stays open for the minimum time.
func (p *Printer) PrintImages(imgs []image.Image) error {
	if len(imgs) == 0 {
		return nil
	}

	if !p.Enabled {
		// Queue all images in a closure so they replay in order when re-enabled.
		p.queue = append(p.queue, func() error {
			return p.PrintImages(imgs)
		})
		return fmt.Errorf("%w: queuing %d image(s)", ErrPrinterOffline, len(imgs))
	}

	// Prepare all images before dialing so the connection is held for the
	// minimum time.
	prepared := make([]image.Image, len(imgs))
	for i, img := range imgs {
		prepared[i] = PrepareImage(img)
	}

	close, err := p.start()
	if err != nil {
		slog.Error("printer start", "err", err)
		return err
	}
	defer close()

	p.Reset()
	for i, img := range prepared {
		if err := p.printImage(img); err != nil {
			slog.Error("printImages failed", "index", i, "err", err)
			return fmt.Errorf("image %d: %w", i, err)
		}
	}
	return nil
}

// PrintTypst compiles Typst source code and prints the resulting raster image.
func (p *Printer) PrintTypst(source string) error {
	if !p.Enabled {
		p.queue = append(p.queue, func() error {
			return p.PrintTypst(source)
		})
		return fmt.Errorf("%w: queuing typst doc", ErrPrinterOffline)
	}

	img, err := render.RenderSourceToImage(source, "doc")
	if err != nil {
		return err
	}

	return p.PrintImage(img)
}

// PrintTypstFile compiles an existing .typ file and prints the resulting raster image.
func (p *Printer) PrintTypstFile(filePath string) error {
	if !p.Enabled {
		p.queue = append(p.queue, func() error {
			return p.PrintTypstFile(filePath)
		})
		return fmt.Errorf("%w: queuing typst file", ErrPrinterOffline)
	}

	img, err := render.RenderFileToImage(filePath)
	if err != nil {
		return err
	}

	return p.PrintImage(img)
}
