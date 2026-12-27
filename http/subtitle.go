package fbhttp

import (
	"bytes"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/asticode/go-astisub"

	"github.com/filebrowser/filebrowser/v2/files"
)

var srtLineBreakTag = regexp.MustCompile(`(?i)<br(?:\s+[^>]*)?\s*/?>`)

// Converting subtitles materializes both a parsed document and a WebVTT
// buffer. Direct WebVTT responses stream without holding a conversion slot.
const maxSubtitleBytes = 4 << 20

var subtitleConversions = make(chan struct{}, 2)

var subtitleHandler = withUser(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	if !d.user.Perm.Download {
		return http.StatusAccepted, nil
	}

	file, err := files.NewFileInfo(&files.FileOptions{
		Fs:         d.user.Fs,
		Path:       r.URL.Path,
		Modify:     d.user.Perm.Modify,
		Expand:     false,
		ReadHeader: d.server.TypeDetectionByHeader,
		Checker:    d,
	})
	if err != nil {
		return errToStatus(err), err
	}

	if file.IsDir {
		return http.StatusBadRequest, nil
	}

	return subtitleFileHandler(w, r, file)
})

func subtitleFileHandler(w http.ResponseWriter, r *http.Request, file *files.FileInfo) (int, error) {
	// if its not a subtitle file, reject
	if !files.IsSupportedSubtitle(file.Name) {
		return http.StatusBadRequest, nil
	}
	if file.Size > maxSubtitleBytes {
		return http.StatusRequestEntityTooLarge, nil
	}

	fd, err := file.Fs.Open(file.Path)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	defer fd.Close()

	if setFileValidator(w, r, fileVariantKey(file, "subtitle-vtt")) {
		return 0, nil
	}
	info, err := fd.Stat()
	if err != nil {
		return errToStatus(err), err
	}
	if info.Size() > maxSubtitleBytes {
		return http.StatusRequestEntityTooLarge, nil
	}
	src := io.NewSectionReader(fd, 0, info.Size())
	// load subtitle for conversion to vtt
	var sub *astisub.Subtitles
	name := strings.ToLower(file.Name)
	if !strings.HasSuffix(name, ".vtt") {
		select {
		case subtitleConversions <- struct{}{}:
			defer func() { <-subtitleConversions }()
		default:
			w.Header().Set("Retry-After", "1")
			return http.StatusServiceUnavailable, nil
		}
	}
	if strings.HasSuffix(name, ".srt") {
		content, readErr := io.ReadAll(src)
		if readErr != nil {
			return http.StatusInternalServerError, readErr
		}
		sub, err = astisub.ReadFromSRT(bytes.NewReader(normalizeSRTLineBreaks(content)))
	} else if strings.HasSuffix(name, ".ass") || strings.HasSuffix(name, ".ssa") {
		sub, err = astisub.ReadFromSSA(src)
	}
	if err != nil {
		return http.StatusInternalServerError, err
	}

	setContentDisposition(w, r, file)
	w.Header().Add("Content-Security-Policy", `script-src 'none';`)
	// force type to text/vtt
	w.Header().Set("Content-Type", "text/vtt")

	// serve vtt file directly
	if sub == nil {
		http.ServeContent(w, r, file.Name, file.ModTime, src)
		return 0, nil
	}

	// convert others to vtt and serve from buffer
	var buf = &bytes.Buffer{}
	err = sub.WriteToWebVTT(buf)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	http.ServeContent(w, r, file.Name, file.ModTime, bytes.NewReader(buf.Bytes()))
	return 0, nil
}

func normalizeSRTLineBreaks(content []byte) []byte {
	return srtLineBreakTag.ReplaceAll(content, []byte("\n"))
}
