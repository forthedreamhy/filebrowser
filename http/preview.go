//go:generate go-enum --sql --marshal --names --file $GOFILE
package fbhttp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/spf13/afero"
	"golang.org/x/sync/singleflight"

	"github.com/filebrowser/filebrowser/v2/files"
	"github.com/filebrowser/filebrowser/v2/img"
)

/*
ENUM(
thumb
big
)
*/
type PreviewSize int

type ImgService interface {
	FormatFromExtension(ext string) (img.Format, error)
	Resize(ctx context.Context, in io.Reader, width, height int, out io.Writer, options ...img.Option) error
}

type FileCache interface {
	Store(ctx context.Context, key string, value []byte) error
	Load(ctx context.Context, key string) ([]byte, bool, error)
	Delete(ctx context.Context, key string) error
}

const (
	maxPendingPreviews = 32
	previewTimeout     = 10 * time.Second
)

type imagePreviews struct {
	svc    ImgService
	cache  FileCache
	active chan struct{}
	jobs   singleflight.Group
}

func newImagePreviews(svc ImgService, cache FileCache) *imagePreviews {
	return &imagePreviews{svc: svc, cache: cache, active: make(chan struct{}, maxPendingPreviews)}
}

func previewHandler(imgSvc ImgService, fileCache FileCache, enableThumbnails, resizePreview bool) handleFunc {
	previews := newImagePreviews(imgSvc, fileCache)
	return withUser(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
		if !d.user.Perm.Download {
			return http.StatusAccepted, nil
		}
		vars := mux.Vars(r)

		previewSize, err := ParsePreviewSize(vars["size"])
		if err != nil {
			return http.StatusBadRequest, err
		}

		// mux.Vars does not get the canonicalization withUser applies.
		name := slashClean(vars["path"])
		// Known image extensions already determine the type. Only sniff other
		// files so cache hits don't have to open the original image.
		knownImage := strings.HasPrefix(mime.TypeByExtension(filepath.Ext(name)), "image/")
		file, err := files.NewFileInfo(&files.FileOptions{
			Fs:         d.user.Fs,
			Path:       name,
			Modify:     d.user.Perm.Modify,
			Expand:     !knownImage,
			ReadHeader: d.server.TypeDetectionByHeader,
			Checker:    d,
		})
		if err != nil {
			return errToStatus(err), err
		}
		if knownImage && !file.IsDir && !files.IsNamedPipe(file.Mode) {
			file.Type = "image"
		}

		setContentDisposition(w, r, file)

		switch file.Type {
		case "image":
			return previews.serve(w, r, file, previewSize, enableThumbnails, resizePreview)
		default:
			return http.StatusNotImplemented, fmt.Errorf("can't create preview for %s type", file.Type)
		}
	})
}

func (p *imagePreviews) serve(
	w http.ResponseWriter,
	r *http.Request,
	file *files.FileInfo,
	previewSize PreviewSize,
	enableThumbnails, resizePreview bool,
) (int, error) {
	if file.Size > img.MaxImageBytes {
		return http.StatusRequestEntityTooLarge, img.ErrImageTooLarge
	}
	// Include active readers and pending cache writes, not only decoders.
	select {
	case p.active <- struct{}{}:
		defer func() { <-p.active }()
	default:
		w.Header().Set("Retry-After", "1")
		return http.StatusServiceUnavailable, nil
	}

	if (previewSize == PreviewSizeBig && !resizePreview) ||
		(previewSize == PreviewSizeThumb && !enableThumbnails) {
		return originalPreview(w, r, file)
	}

	format, err := p.svc.FormatFromExtension(file.Extension)
	// Unsupported extensions directly return the raw data
	if errors.Is(err, img.ErrUnsupportedFormat) || format == img.FormatGif {
		return originalPreview(w, r, file)
	}
	if err != nil {
		return errToStatus(err), err
	}

	cacheKey := previewCacheKey(file, previewSize)
	if setFileValidator(w, r, cacheKey) {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), previewTimeout)
	defer cancel()
	resizedImage, err := p.load(ctx, file, previewSize, cacheKey)
	if errors.Is(err, context.DeadlineExceeded) {
		w.Header().Set("Retry-After", "1")
		return http.StatusServiceUnavailable, err
	}
	if err != nil {
		return errToStatus(err), err
	}

	// Thumbnails are encoded as JPEG even when the source name ends in .png.
	if previewSize == PreviewSizeThumb && w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "image/jpeg")
	}
	http.ServeContent(w, r, file.Name, file.ModTime, bytes.NewReader(resizedImage))

	return 0, nil
}

// Coalesce only after the caller's own permission and scope checks. The key
// includes the filesystem root, version and output size.
func (p *imagePreviews) load(ctx context.Context, file *files.FileInfo, size PreviewSize, key string) ([]byte, error) {
	for ctx.Err() == nil {
		value, err, shared := p.jobs.Do(key, func() (any, error) {
			data, ok, err := p.cache.Load(ctx, key)
			if err != nil || ok {
				return data, err
			}
			data, err = createPreview(ctx, p.svc, file, size)
			if err != nil {
				return nil, err
			}
			// Publish before releasing the flight and its admission slot.
			if err := p.cache.Store(ctx, key, data); err != nil {
				log.Printf("failed to cache resized image: %T", err)
			}
			return data, nil
		})
		if shared && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			// The leading request ended. Remaining clients may try again.
			continue
		}
		if err != nil {
			return nil, err
		}
		return value.([]byte), ctx.Err()
	}
	return nil, ctx.Err()
}

func originalPreview(w http.ResponseWriter, r *http.Request, file *files.FileInfo) (int, error) {
	fd, err := file.Fs.Open(file.Path)
	if err != nil {
		return errToStatus(err), err
	}
	defer fd.Close()
	reader, err := previewSourceReader(fd)
	if err != nil {
		return errToStatus(err), err
	}
	// Vector images and browser-only codecs can still be streamed. Apply
	// dimensions when a registered decoder recognizes the raster.
	if _, _, err = img.PreviewConfig(reader); errors.Is(err, img.ErrImageTooLarge) {
		return errToStatus(err), err
	}
	if _, err = reader.Seek(0, io.SeekStart); err != nil {
		return errToStatus(err), err
	}
	return serveRawFile(w, r, file, reader)
}

// Recheck the opened file and pin the maximum readable length even if the
// file grows after the initial metadata lookup.
func previewSourceReader(fd afero.File) (*io.SectionReader, error) {
	info, err := fd.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > img.MaxImageBytes {
		return nil, img.ErrImageTooLarge
	}
	return io.NewSectionReader(fd, 0, info.Size()), nil
}

func createPreview(ctx context.Context, imgSvc ImgService,
	file *files.FileInfo, previewSize PreviewSize) ([]byte, error) {
	fd, err := file.Fs.Open(file.Path)
	if err != nil {
		return nil, err
	}
	defer fd.Close()
	reader, err := previewSourceReader(fd)
	if err != nil {
		return nil, err
	}

	var (
		width   int
		height  int
		options []img.Option
	)

	switch previewSize {
	case PreviewSizeBig:
		width = 1080
		height = 1080
		options = append(options, img.WithMode(img.ResizeModeFit), img.WithQuality(img.QualityMedium))
	case PreviewSizeThumb:
		width = 256
		height = 256
		options = append(options, img.WithMode(img.ResizeModeFill), img.WithQuality(img.QualityLow), img.WithFormat(img.FormatJpeg))
	default:
		return nil, img.ErrUnsupportedFormat
	}

	buf := &bytes.Buffer{}
	if err := imgSvc.Resize(ctx, reader, width, height, buf, options...); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

func previewCacheKey(f *files.FileInfo, previewSize PreviewSize) string {
	return fileVariantKey(f, "preview-"+previewSize.String())
}
