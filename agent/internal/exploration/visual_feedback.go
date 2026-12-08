package exploration

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"io"
)

const (
	visualGridCols          = 8
	visualGridRows          = 16
	visualGridSize          = visualGridCols * visualGridRows
	visualCellDeltaMin      = 12
	visualChangeRatioCutoff = 0.04
	maxVisualPNGDimension   = 8192
)

// FrameSource provides lightweight screenshots for visual progress verification
// on Flutter, Unity, WebView, and custom-canvas screens where the accessibility
// hierarchy may not reflect visual changes.
type FrameSource interface {
	CapturePNG(context.Context) ([]byte, error)
}

// FrameSourceFunc adapts a plain screenshot function into a FrameSource.
type FrameSourceFunc func(context.Context) ([]byte, error)

func (f FrameSourceFunc) CapturePNG(ctx context.Context) ([]byte, error) {
	if f == nil {
		return nil, nil
	}
	return f(ctx)
}

// visualSignature stores an 8x16 luminance grid of the application body area
// (excluding the top status bar band so system clock ticks do not create noise).
type visualSignature struct {
	valid bool
	cells [visualGridSize]uint8
}

// streamPNGScanlines parses an 8-bit non-interlaced RGB/RGBA PNG and streams
// unfiltered scanlines to onRow without linking Go's full image/png decoder or
// allocating a full-screen RGBA buffer. If rowLimit is non-nil, decoding stops
// after rowLimit(width, height) scanlines.
func streamPNGScanlines(
	pngBytes []byte,
	minW, minH int,
	rowLimit func(width, height int) int,
	onRow func(y, width, height, bpp int, row []byte),
) (width, height, decodedRows int, ok bool) {
	if len(pngBytes) < 33 || string(pngBytes[:8]) != "\x89PNG\r\n\x1a\n" {
		return 0, 0, 0, false
	}
	var bpp int
	var idat bytes.Buffer
	pos := 8
	for pos+12 <= len(pngBytes) {
		chunkLen := int(binary.BigEndian.Uint32(pngBytes[pos : pos+4]))
		chunkType := string(pngBytes[pos+4 : pos+8])
		dataStart := pos + 8
		if chunkLen < 0 || chunkLen > len(pngBytes)-dataStart-4 {
			return 0, 0, 0, false
		}
		dataEnd := dataStart + chunkLen
		switch chunkType {
		case "IHDR":
			if chunkLen < 13 {
				return 0, 0, 0, false
			}
			width = int(binary.BigEndian.Uint32(pngBytes[dataStart : dataStart+4]))
			height = int(binary.BigEndian.Uint32(pngBytes[dataStart+4 : dataStart+8]))
			bitDepth := pngBytes[dataStart+8]
			colorType := pngBytes[dataStart+9]
			interlace := pngBytes[dataStart+12]
			if bitDepth != 8 || interlace != 0 {
				return 0, 0, 0, false
			}
			switch colorType {
			case 2: // RGB
				bpp = 3
			case 6: // RGBA
				bpp = 4
			default:
				return 0, 0, 0, false
			}
		case "IDAT":
			idat.Write(pngBytes[dataStart:dataEnd])
		case "IEND":
			pos = len(pngBytes)
			continue
		}
		pos = dataEnd + 4
	}
	rawIDAT := idat.Bytes()
	if width < minW || height < minH || width > maxVisualPNGDimension || height > maxVisualPNGDimension || bpp == 0 || len(rawIDAT) < 6 {
		return 0, 0, 0, false
	}
	// PNG IDAT uses a standard 2-byte zlib header (CMF/FLG) followed by raw DEFLATE.
	// Reject non-DEFLATE compression methods and preset-dictionary streams (FDICT).
	if (rawIDAT[0]&0x0f) != 8 || (rawIDAT[1]&0x20) != 0 {
		return 0, 0, 0, false
	}
	limit := height
	if rowLimit != nil {
		limit = rowLimit(width, height)
		if limit < 1 {
			limit = 1
		}
		if limit > height {
			limit = height
		}
	}
	zr := flate.NewReader(bytes.NewReader(rawIDAT[2:]))
	defer zr.Close()

	stride := width * bpp
	prev := make([]byte, stride)
	curr := make([]byte, stride)
	filterBuf := make([]byte, 1)

	for y := 0; y < limit; y++ {
		if _, err := io.ReadFull(zr, filterBuf); err != nil {
			return 0, 0, 0, false
		}
		if _, err := io.ReadFull(zr, curr); err != nil {
			return 0, 0, 0, false
		}
		unfilterPNGScanline(filterBuf[0], curr, prev, bpp)
		onRow(y, width, height, bpp, curr)
		prev, curr = curr, prev
	}
	return width, height, limit, true
}

// computeVisualSignature streams 8-bit RGB/RGBA PNG scanlines directly into an
// 8x16 luminance grid without linking Go's full image/color/png decoders or
// allocating a full-screen RGBA buffer on the device.
func computeVisualSignature(pngBytes []byte) (visualSignature, bool) {
	var sums [visualGridSize]uint64
	var counts [visualGridSize]uint64
	var topY, botY, bodyH, stepX int
	_, _, _, ok := streamPNGScanlines(pngBytes, visualGridCols, visualGridRows, nil, func(y, width, height, bpp int, curr []byte) {
		if y == 0 {
			topY = (height * 6) / 100
			botY = height - (height*4)/100
			if botY-topY < visualGridRows {
				topY, botY = 0, height
			}
			bodyH = botY - topY
			stepX = max(1, width/(visualGridCols*4))
		}
		if y >= topY && y < botY {
			row := ((y - topY) * visualGridRows) / bodyH
			if row >= visualGridRows {
				row = visualGridRows - 1
			}
			for x := 0; x < width; x += stepX {
				col := (x * visualGridCols) / width
				if col >= visualGridCols {
					col = visualGridCols - 1
				}
				off := x * bpp
				r, g, b := uint64(curr[off]), uint64(curr[off+1]), uint64(curr[off+2])
				lum := (299*r + 587*g + 114*b) / 1000
				idx := row*visualGridCols + col
				sums[idx] += lum
				counts[idx]++
			}
		}
	})
	if !ok {
		return visualSignature{}, false
	}

	var sig visualSignature
	sig.valid = true
	for i := 0; i < visualGridSize; i++ {
		if counts[i] > 0 {
			sig.cells[i] = uint8(sums[i] / counts[i])
		}
	}
	return sig, true
}

func unfilterPNGScanline(filter byte, curr, prev []byte, bpp int) {
	switch filter {
	case 0: // None
	case 1: // Sub
		for i := bpp; i < len(curr); i++ {
			curr[i] += curr[i-bpp]
		}
	case 2: // Up
		for i := 0; i < len(curr); i++ {
			curr[i] += prev[i]
		}
	case 3: // Average
		for i := 0; i < len(curr); i++ {
			var left int
			if i >= bpp {
				left = int(curr[i-bpp])
			}
			curr[i] += byte((left + int(prev[i])) >> 1)
		}
	case 4: // Paeth
		for i := 0; i < len(curr); i++ {
			var a, c int
			if i >= bpp {
				a = int(curr[i-bpp])
				c = int(prev[i-bpp])
			}
			b := int(prev[i])
			curr[i] += byte(paethPredictor(a, b, c))
		}
	}
}

func paethPredictor(a, b, c int) int {
	p := a + b - c
	pa := absInt(p - a)
	pb := absInt(p - b)
	pc := absInt(p - c)
	if pa <= pb && pa <= pc {
		return a
	}
	if pb <= pc {
		return b
	}
	return c
}

// visualDiffRatio returns the fraction of body grid cells whose luminance
// shifted by at least visualCellDeltaMin.
func visualDiffRatio(before, after visualSignature) float64 {
	if !before.valid || !after.valid {
		return 0
	}
	changed := 0
	for i := 0; i < visualGridSize; i++ {
		diff := absInt(int(before.cells[i]) - int(after.cells[i]))
		if diff >= visualCellDeltaMin {
			changed++
		}
	}
	return float64(changed) / float64(visualGridSize)
}

func visuallyChanged(before, after visualSignature) bool {
	return visualDiffRatio(before, after) >= visualChangeRatioCutoff
}
