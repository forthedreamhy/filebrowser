package img

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"io"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

func TestPreviewConfigLimits(t *testing.T) {
	frame := image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.Black, color.White})
	for _, tc := range []struct {
		width, height int
		want          error
	}{
		{MaxImageWidth, 1, nil}, {1, MaxImageHeight, nil}, {6000, 6000, nil},
		{MaxImageWidth + 1, 1, ErrImageTooLarge}, {1, MaxImageHeight + 1, ErrImageTooLarge},
		{6000, 6001, ErrImageTooLarge},
	} {
		var data bytes.Buffer
		require.NoError(t, gif.EncodeAll(&data, &gif.GIF{Image: []*image.Paletted{frame}, Delay: []int{0}, Config: image.Config{ColorModel: frame.Palette, Width: tc.width, Height: tc.height}}))
		_, _, err := PreviewConfig(&data)
		require.ErrorIs(t, err, tc.want, "%dx%d", tc.width, tc.height)
	}
}

func TestResizePixelBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := New(2)
		file := newGrayPng(t, 8, 8)
		defer file.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		// Only 63 pixels remain, one less than the incoming image needs.
		reserved := decodeCost{pixels: maxConcurrentPixels - 63, bytes: 1}
		require.NoError(t, svc.budget.acquire(ctx, reserved))
		result := make(chan error, 1)
		go func() { result <- svc.Resize(ctx, file, 8, 8, io.Discard) }()
		synctest.Wait()
		require.Empty(t, result)
		cancel()
		require.ErrorIs(t, <-result, context.Canceled)
		svc.budget.release(reserved)
		require.Zero(t, svc.sem.GetCount())
		_, err := file.Seek(0, io.SeekStart)
		require.NoError(t, err)
		require.NoError(t, svc.Resize(t.Context(), file, 8, 8, io.Discard))
		require.Zero(t, svc.budget.used)
	})
}

func TestPreviewTIFFDirectoryAtEnd(t *testing.T) {
	file := newGrayTiff(t, 2048, 2050)
	defer file.Close()
	metadata, err := file.Stat()
	require.NoError(t, err)
	require.Greater(t, metadata.Size(), int64(maxHeaderBytes))
	sr := io.NewSectionReader(file, 0, metadata.Size())
	info, format, err := PreviewConfig(sr)
	require.NoError(t, err)
	require.Equal(t, "tiff", format)
	require.Equal(t, 2050, info.Height)
	sr = io.NewSectionReader(file, 0, metadata.Size())
	require.NoError(t, New(1).Resize(t.Context(), sr, 256, 256, io.Discard))
}
