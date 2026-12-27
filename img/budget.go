package img

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"math"
	"os"
	"runtime/debug"
	"sync"
)

type decodeCost struct {
	pixels int
	bytes  int64
}

// Estimate live raster allocations, not the compressed file size. Fit uses
// horizontal and vertical passes; allow for rotation and an encoded output.
func resizeCost(info image.Config, width, height int, config resizeConfig) decodeCost {
	pixels := info.Width * info.Height
	bpp := int64(4)
	model := info.ColorModel
	if model == color.RGBA64Model || model == color.NRGBA64Model || model == color.Gray16Model {
		// A grayscale PNG with a transparency key decodes to NRGBA64.
		bpp = 8
	}
	longSide := max(info.Width, info.Height)
	w, h := int64(min(width, longSide)), int64(min(height, longSide))
	work := int64(pixels)*bpp + 8*w*h + (2 << 20)
	if config.resizeMode != ResizeModeFill || config.quality != QualityLow {
		work += 4 * w * int64(longSide)
	}
	return decodeCost{pixels: pixels, bytes: work}
}

// Progressive JPEGs retain a 32-bit coefficient per sample across scans.
// Match the SOF2 frame dimensions so an embedded thumbnail doesn't count.
func jpegScanBytes(header []byte, info image.Config) int64 {
	components := 3
	switch info.ColorModel {
	case color.GrayModel:
		components = 1
	case color.CMYKModel:
		components = 4
	}
	frame := []byte{0xff, 0xc2, 0, byte(8 + 3*components), 8,
		byte(info.Height >> 8), byte(info.Height), byte(info.Width >> 8), byte(info.Width), byte(components)}
	i := bytes.Index(header, frame)
	if i < 0 {
		return 0
	}
	// Account for chroma subsampling in the common 4:2:0 case.
	samples := int64(info.Width * info.Height)
	if components == 3 && len(header) >= i+19 &&
		header[i+11] == 0x22 && header[i+14] == 0x11 && header[i+17] == 0x11 {
		return 6 * samples
	}
	return int64(4*components) * samples
}

// Reserve both resources together. When a container is resized, queued
// previews recheck its limit against the actual reservations still in use.
type decodeBudget struct {
	limit      func() int64
	mu         sync.Mutex
	used       decodeCost
	changed    chan struct{}
	setGoLimit func(int64) int64
	lastLimit  int64
}

// ManageGoMemoryLimit opts the server into a process-wide soft limit. Call
// before serving requests. Leave explicit runtime settings untouched.
func (s *Service) ManageGoMemoryLimit() {
	if _, set := os.LookupEnv("GOMEMLIMIT"); !set && debug.SetMemoryLimit(-1) == math.MaxInt64 {
		s.budget.setGoLimit = debug.SetMemoryLimit
	}
}

// Serializing large previews alone cannot bound unreclaimed heap from earlier
// requests. Leave a third for non-Go allocations, file cache and GC overshoot.
func (b *decodeBudget) updateGoLimit(limit int64) {
	if b.setGoLimit == nil || b.lastLimit == limit {
		return
	}
	target := int64(math.MaxInt64)
	if limit > 0 {
		target = limit - limit/3
	}
	b.setGoLimit(target)
	b.lastLimit = limit
}

func (b *decodeBudget) acquire(ctx context.Context, cost decodeCost) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		limit := b.limit()
		b.mu.Lock()
		b.updateGoLimit(limit)
		// Reserve a quarter for simultaneous decodes. A larger image may
		// run alone if it still leaves a quarter for the rest of the server.
		budget := int64(192 << 20)
		if limit > 0 {
			budget = limit / 4
			if cost.bytes > limit-budget {
				b.mu.Unlock()
				return ErrImageTooLarge
			}
		}
		if b.used.pixels+cost.pixels <= maxConcurrentPixels &&
			(b.used.bytes == 0 || b.used.bytes+cost.bytes <= budget) {
			b.used.pixels += cost.pixels
			b.used.bytes += cost.bytes
			b.mu.Unlock()
			return nil
		}
		if b.changed == nil {
			b.changed = make(chan struct{})
		}
		changed := b.changed
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (b *decodeBudget) release(cost decodeCost) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used.pixels -= cost.pixels
	b.used.bytes -= cost.bytes
	if b.changed != nil {
		close(b.changed)
		b.changed = nil
	}
}
