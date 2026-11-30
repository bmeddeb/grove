package importexport

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"

	"github.com/signintech/gopdf"
	_ "golang.org/x/image/webp"

	"github.com/bmeddeb/grove/core/document"
)

// Bound image decoding even for assets whose encoded files are small.
const maxPDFImagePixels = 16 << 20

type pdfImage struct {
	holder        gopdf.ImageHolder
	width, height float64
}

func (p *pdfRenderer) image(node *document.Node, x float64) {
	id := node.AssetID()
	img, cached := p.imageCache[id]
	if !cached && p.images != nil {
		data, err := p.images(id)
		if err != nil {
			p.err = fmt.Errorf("load PDF image: %w", err)
			return
		}
		img = preparePDFImage(data)
		p.imageCache[id] = img
	}
	if img.holder != nil {
		scale := min(.75, (p.right-x)/img.width, (p.bottom-p.top)/img.height)
		width, height := img.width*scale, img.height*scale
		p.reserve(height)
		if err := p.pdf.ImageByHolder(img.holder, x, p.y, &gopdf.Rect{W: width, H: height}); err == nil {
			p.y += height + 5*p.scale
			return
		}
	}
	alt, _ := node.Attrs["alt"].(string)
	if alt == "" {
		alt = "[Image unavailable]"
	}
	p.paragraph([]pdfSpan{{text: alt, pdfStyle: pdfStyle{italic: true}}}, x, 10, "")
}

func preparePDFImage(data []byte) pdfImage {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > maxPDFImagePixels/config.Height {
		return pdfImage{}
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return pdfImage{}
	}
	if format != "jpeg" {
		// Normalize varied color models and convert GIF/WebP to one static
		// raster frame for the PDF writer.
		raster := image.NewNRGBA(decoded.Bounds())
		draw.Draw(raster, raster.Bounds(), decoded, decoded.Bounds().Min, draw.Src)
		var buf bytes.Buffer
		if err := png.Encode(&buf, raster); err != nil {
			return pdfImage{}
		}
		data = buf.Bytes()
	}
	holder, err := gopdf.ImageHolderByBytes(data)
	if err != nil {
		return pdfImage{}
	}
	return pdfImage{holder, float64(config.Width), float64(config.Height)}
}
