package img

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"math"
	"testing"
	"testing/synctest"

	"github.com/disintegration/imaging"
	"github.com/stretchr/testify/require"
)

func TestDecodeConcurrency(t *testing.T) {
	for _, tc := range []struct {
		name     string
		limit    int64
		model    color.Model
		parallel int
	}{
		{"unlimited", 0, color.NRGBAModel, 2},
		{"small container", 512 << 20, color.NRGBAModel, 1},
		{"standard", 1 << 30, color.NRGBAModel, 3},
		{"high bit depth", 1 << 30, color.NRGBA64Model, 2},
		{"grayscale with transparency", 1 << 30, color.Gray16Model, 2},
		{"large container", 2 << 30, color.NRGBAModel, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := decodeBudget{limit: func() int64 { return tc.limit }}
				cost := resizeCost(image.Config{ColorModel: tc.model, Width: 4000, Height: 3000}, 1080, 1080, resizeConfig{})
				for range tc.parallel {
					require.NoError(t, b.acquire(t.Context(), cost))
				}
				done := make(chan error, 1)
				go func() { done <- b.acquire(t.Context(), cost) }()
				synctest.Wait()
				require.Empty(t, done)
				b.release(cost)
				require.NoError(t, <-done)
				for range tc.parallel {
					b.release(cost)
				}
				require.Zero(t, b.used)
			})
		})
	}
}

func TestProgressiveJPEGCost(t *testing.T) {
	const w, h = 320, 240
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)), nil))
	header := buf.Bytes()
	info, _, err := PreviewConfig(bytes.NewReader(header))
	require.NoError(t, err)
	require.Zero(t, jpegScanBytes(header, info))
	start := bytes.Index(header, []byte{0xff, 0xc0})
	require.GreaterOrEqual(t, start, 0)
	header[start+1] = 0xc2
	require.Equal(t, int64(6*w*h), jpegScanBytes(header, info))
	header[start+11] = 0x11
	require.Equal(t, int64(12*w*h), jpegScanBytes(header, info))
	info.Width++
	require.Zero(t, jpegScanBytes(header, info))
}

func TestDecodeLimitChangesWhileQueued(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit := int64(1 << 30)
		b := decodeBudget{limit: func() int64 { return limit }}
		cost := decodeCost{pixels: 12_000_000, bytes: 96 << 20}
		require.NoError(t, b.acquire(t.Context(), cost))
		require.NoError(t, b.acquire(t.Context(), cost))
		done := make(chan error, 1)
		go func() { done <- b.acquire(t.Context(), cost) }()
		synctest.Wait()
		limit = 512 << 20
		b.release(cost)
		synctest.Wait()
		require.Empty(t, done)
		b.release(cost)
		require.NoError(t, <-done)
		limit = 1 << 30
		require.NoError(t, b.acquire(t.Context(), cost))
		b.release(cost)
		b.release(cost)
		require.Zero(t, b.used)
	})
}

func TestGoMemoryLimit(t *testing.T) {
	t.Setenv("GOMEMLIMIT", "128MiB")
	svc := New(1)
	svc.ManageGoMemoryLimit()
	require.Nil(t, svc.budget.setGoLimit)

	var targets []int64
	b := decodeBudget{setGoLimit: func(target int64) int64 {
		targets = append(targets, target)
		return 0
	}}
	for _, limit := range []int64{0, 768 << 20, 768 << 20, 384 << 20, 0} {
		b.updateGoLimit(limit)
	}
	require.Equal(t, []int64{512 << 20, 256 << 20, math.MaxInt64}, targets)
}

func TestDecodeReservationCleanup(t *testing.T) {
	svc := New(1)
	file := newGrayPng(t, 128, 128)
	defer file.Close()
	data, err := io.ReadAll(file)
	require.NoError(t, err)
	resize := func(p []byte) error {
		return svc.Resize(t.Context(), bytes.NewReader(p), 64, 64, io.Discard)
	}
	svc.budget.limit = func() int64 { return 2 << 20 }
	require.ErrorIs(t, resize(data), ErrImageTooLarge)
	svc.budget.limit = func() int64 { return 0 }
	require.Error(t, resize(data[:len(data)-12]))
	require.Zero(t, svc.budget.used)
	require.NoError(t, resize(data))
	require.Zero(t, svc.sem.GetCount())
	require.Zero(t, svc.budget.used)
}

func TestThumbnailMatchesCenterCrop(t *testing.T) {
	for _, rect := range []image.Rectangle{image.Rect(0, 0, 305, 202), image.Rect(3, 5, 205, 310)} {
		ycc := image.NewYCbCr(rect, image.YCbCrSubsampleRatio420)
		for i := range ycc.Cb {
			ycc.Cb[i], ycc.Cr[i] = uint8(i), uint8(i*3)
		}
		expected := imaging.Fill(ycc, 64, 64, imaging.Center, imaging.NearestNeighbor)
		require.Equal(t, expected, fill(ycc, 64, 64, QualityLow))

		for _, src := range []draw.Image{image.NewNRGBA(rect), image.NewNRGBA64(rect)} {
			for y := rect.Min.Y; y < rect.Max.Y; y++ {
				for x := rect.Min.X; x < rect.Max.X; x++ {
					src.Set(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 5, A: uint8(x + y)})
				}
			}
			want := imaging.Fill(src, 64, 64, imaging.Center, imaging.NearestNeighbor)
			require.Equal(t, want, fill(src, 64, 64, QualityLow))
		}
	}
}
