package fbhttp

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/afero"

	"github.com/filebrowser/filebrowser/v2/files"
)

// Include the complete filesystem root. A URL such as /api/raw/report.pdf can
// represent a different file after switching teams in the same browser.
func fileVariantKey(file *files.FileInfo, variant string) string {
	name := file.RealPath()
	if base := files.BasePath(file.Fs); base != nil {
		name = afero.FullBaseFsPath(base, file.Path)
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d:%d", name, variant, file.Size, file.ModTime.UnixNano())))
	return hex.EncodeToString(sum[:])
}

// A date alone identifies neither the team nor updates within one second.
// Fast-path the common revalidation before decoding images or subtitles.
// Leave compound conditions and byte ranges to http.ServeContent.
func setFileValidator(w http.ResponseWriter, r *http.Request, key string) bool {
	tag := `"` + key + `"`
	w.Header().Set("ETag", tag)
	w.Header().Set("Cache-Control", fileCacheControl)
	r.Header.Del("If-Modified-Since")
	if v := r.Header.Get("If-Range"); v != "" && !strings.HasPrefix(v, `"`) {
		r.Header.Del("Range")
	}
	if r.Header.Get("If-Match") != "" || r.Header.Get("If-Unmodified-Since") != "" {
		return false
	}
	if value := r.Header.Get("If-None-Match"); value == tag || value == "W/"+tag {
		w.Header().Del("Content-Type")
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	return false
}
