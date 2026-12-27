//go:generate go-enum --sql --marshal --file $GOFILE
package img

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"

	"github.com/disintegration/imaging"
	"github.com/dsoprea/go-exif/v3"
	"github.com/marusama/semaphore/v2"
	_ "golang.org/x/image/webp" // Check dimensions of passthrough WebP previews.

	exifcommon "github.com/dsoprea/go-exif/v3/common"
)

// ErrUnsupportedFormat means the given image format is not supported.
var ErrUnsupportedFormat = errors.New("unsupported image format")

// ErrImageTooLarge means the image is too large to create a thumbnail.
var ErrImageTooLarge = errors.New("image too large for thumbnail generation")

// Bound both the compressed source and its much larger decoded raster.
const (
	MaxImageBytes       = 50 << 20
	MaxImageWidth       = 10000
	MaxImageHeight      = 10000
	MaxImagePixels      = 36_000_000
	maxConcurrentPixels = 48_000_000
	maxHeaderBytes      = 4 << 20
)

// Service
type Service struct {
	sem    semaphore.Semaphore
	budget decodeBudget
}

func New(workers int) *Service {
	return &Service{
		sem:    semaphore.New(workers),
		budget: decodeBudget{limit: containerMemoryLimit},
	}
}

// Format is an image file format.
/*
ENUM(
jpeg
png
gif
tiff
bmp
)
*/
type Format int

func (x Format) toImaging() imaging.Format {
	switch x {
	case FormatJpeg:
		return imaging.JPEG
	case FormatPng:
		return imaging.PNG
	case FormatGif:
		return imaging.GIF
	case FormatTiff:
		return imaging.TIFF
	case FormatBmp:
		return imaging.BMP
	default:
		return imaging.JPEG
	}
}

/*
ENUM(
high
medium
low
)
*/
type Quality int

func (x Quality) resampleFilter() imaging.ResampleFilter {
	switch x {
	case QualityHigh:
		return imaging.Lanczos
	case QualityMedium:
		return imaging.Box
	case QualityLow:
		return imaging.NearestNeighbor
	default:
		return imaging.Box
	}
}

/*
ENUM(
fit
fill
)
*/
type ResizeMode int

func (s *Service) FormatFromExtension(ext string) (Format, error) {
	format, err := imaging.FormatFromExtension(ext)
	if err != nil {
		return -1, ErrUnsupportedFormat
	}
	switch format {
	case imaging.JPEG:
		return FormatJpeg, nil
	case imaging.PNG:
		return FormatPng, nil
	case imaging.GIF:
		return FormatGif, nil
	case imaging.TIFF:
		return FormatTiff, nil
	case imaging.BMP:
		return FormatBmp, nil
	}
	return -1, ErrUnsupportedFormat
}

type resizeConfig struct {
	format     Format
	resizeMode ResizeMode
	quality    Quality
}

type Option func(*resizeConfig)

func WithFormat(format Format) Option {
	return func(config *resizeConfig) {
		config.format = format
	}
}

func WithMode(mode ResizeMode) Option {
	return func(config *resizeConfig) {
		config.resizeMode = mode
	}
}

func WithQuality(quality Quality) Option {
	return func(config *resizeConfig) {
		config.quality = quality
	}
}

func (s *Service) Resize(ctx context.Context, in io.Reader, width, height int, out io.Writer, options ...Option) error {
	if err := s.sem.Acquire(ctx, 1); err != nil {
		return err
	}
	defer s.sem.Release(1)

	var prefix bytes.Buffer
	header := io.TeeReader(in, &prefix)
	if file, ok := in.(io.ReaderAt); ok {
		// Replay the checked prefix to the decoder while retaining random
		// access to TIFF directories at the end of the bounded source.
		header = struct {
			io.Reader
			io.ReaderAt
		}{header, file}
	}
	info, name, err := PreviewConfig(header)
	if err != nil {
		return err
	}
	format, err := ParseFormat(name)
	if err != nil {
		return ErrUnsupportedFormat
	}
	wrappedReader := io.LimitReader(io.MultiReader(&prefix, in), MaxImageBytes)

	config := resizeConfig{
		format:     format,
		resizeMode: ResizeModeFit,
		quality:    QualityMedium,
	}
	for _, option := range options {
		option(&config)
	}

	cost := resizeCost(info, width, height, config)
	if format == FormatJpeg {
		// Embedded thumbnail lookup may consume the header below.
		cost.bytes += jpegScanBytes(prefix.Bytes(), info)
	}
	if config.quality == QualityLow && format == FormatJpeg {
		thm, newWrappedReader, errThm := getEmbeddedThumbnail(wrappedReader)
		wrappedReader = newWrappedReader
		if errThm == nil {
			if _, typ, checkErr := PreviewConfig(bytes.NewReader(thm)); checkErr == nil && typ == "jpeg" {
				_, err = out.Write(thm)
				return err
			}
		}
	}

	if err := s.budget.acquire(ctx, cost); err != nil {
		return err
	}
	defer s.budget.release(cost)

	img, err := imaging.Decode(wrappedReader, imaging.AutoOrientation(true))
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	switch config.resizeMode {
	case ResizeModeFill:
		img = fill(img, width, height, config.quality)
	case ResizeModeFit:
		fallthrough
	default:
		img = imaging.Fit(img, width, height, config.quality.resampleFilter())
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	return imaging.Encode(out, img, config.format.toImaging())
}

func fill(src image.Image, width, height int, quality Quality) *image.NRGBA {
	type subImager interface {
		SubImage(image.Rectangle) image.Image
	}

	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	filter := quality.resampleFilter()
	if width == height {
		// Fill normally copies the entire center square before resizing. Sample
		// the same pixels directly for downscaled, nearest-neighbor thumbnails.
		if view, ok := src.(subImager); ok && quality == QualityLow && side > width && side >= 100 {
			start := b.Min.Add(image.Pt((b.Dx()-side)/2, (b.Dy()-side)/2))
			square := image.Rect(0, 0, side, side).Add(start)
			return imaging.Resize(view.SubImage(square), width, height, filter)
		}
		// For thin strips Fill scales before cropping, so crop them first.
		if side < 100 {
			src = imaging.CropCenter(src, side, side)
		}
	}
	return imaging.Fill(src, width, height, imaging.Center, filter)
}

// image.DecodeConfig needs Peek to retain an input's ReadAt method. Charge
// sequential reads and TIFF's random metadata reads to the same budget.
type configReader struct {
	*bufio.Reader
	file   io.ReaderAt
	budget *io.LimitedReader
}

func (r configReader) ReadAt(p []byte, offset int64) (int, error) {
	if int64(len(p)) > r.budget.N {
		r.budget.N = 0
		return 0, ErrImageTooLarge
	}
	n, err := r.file.ReadAt(p, offset)
	r.budget.N -= int64(n)
	return n, err
}

// PreviewConfig bounds header buffering before decoding or returning an
// original image through the preview endpoint.
func PreviewConfig(in io.Reader) (image.Config, string, error) {
	r := &io.LimitedReader{R: in, N: maxHeaderBytes}
	var reader io.Reader = r
	if file, ok := in.(io.ReaderAt); ok {
		reader = configReader{Reader: bufio.NewReader(r), file: file, budget: r}
	}
	info, name, err := image.DecodeConfig(reader)
	if err != nil {
		if r.N == 0 {
			return image.Config{}, "", ErrImageTooLarge
		}
		return image.Config{}, "", fmt.Errorf("%s: %w", err.Error(), ErrUnsupportedFormat)
	}
	if info.Width <= 0 || info.Height <= 0 {
		return image.Config{}, "", ErrUnsupportedFormat
	}
	if info.Width > MaxImageWidth || info.Height > MaxImageHeight || info.Width*info.Height > MaxImagePixels {
		return image.Config{}, "", ErrImageTooLarge
	}
	return info, name, nil
}

func getEmbeddedThumbnail(in io.Reader) ([]byte, io.Reader, error) {
	buf := &bytes.Buffer{}
	r := io.TeeReader(in, buf)
	wrappedReader := io.MultiReader(buf, in)

	offset := 0
	offsets := []int{12, 30}
	head := make([]byte, 0xffff)

	_, err := r.Read(head)
	if err != nil {
		return nil, wrappedReader, err
	}

	for _, offset = range offsets {
		if _, err = exif.ParseExifHeader(head[offset:]); err == nil {
			break
		}
	}

	if err != nil {
		return nil, wrappedReader, err
	}

	im, err := exifcommon.NewIfdMappingWithStandard()
	if err != nil {
		return nil, wrappedReader, err
	}

	_, index, err := exif.Collect(im, exif.NewTagIndex(), head[offset:])
	if err != nil {
		return nil, wrappedReader, err
	}

	ifd := index.RootIfd.NextIfd()
	if ifd == nil {
		return nil, wrappedReader, exif.ErrNoThumbnail
	}

	thm, err := ifd.Thumbnail()
	return thm, wrappedReader, err
}
