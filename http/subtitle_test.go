package fbhttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"

	"github.com/filebrowser/filebrowser/v2/files"
)

func TestNormalizeSRTLineBreaks(t *testing.T) {
	input := []byte("first<br>second<BR/>third<br />fourth<br class=\"x\">fifth")
	got := string(normalizeSRTLineBreaks(input))
	want := "first\nsecond\nthird\nfourth\nfifth"
	if got != want {
		t.Fatalf("normalizeSRTLineBreaks() = %q, want %q", got, want)
	}
}

func TestSubtitleFileHandlerConvertsSRTBreakTags(t *testing.T) {
	for _, name := range []string{"sample.srt", "sample.ZH.SRT"} {
		t.Run(name, func(t *testing.T) { checkSRTConversion(t, name) })
	}
}

func TestSubtitleExtension(t *testing.T) {
	for _, name := range []string{"movie.class", "movie-mass", "movie-srt"} {
		if files.IsSupportedSubtitle(name) {
			t.Errorf("%s should not be treated as a subtitle", name)
		}
	}
}

func TestSubtitleConversionLimits(t *testing.T) {
	for _, ext := range []string{".srt", ".ASS", ".ssa"} {
		t.Run(ext, func(t *testing.T) {
			fs := afero.NewMemMapFs()
			path := "/movie" + ext
			require.NoError(t, afero.WriteFile(fs, path, []byte("1"), 0600))
			info := &files.FileInfo{Fs: fs, Path: path, Name: "movie" + ext, Size: (4 << 20) + 1}
			get := func() {
				t.Helper()
				req := httptest.NewRequest(http.MethodGet, "/api/subtitle"+path, http.NoBody)
				status, _ := subtitleFileHandler(httptest.NewRecorder(), req, info)
				require.Equal(t, http.StatusRequestEntityTooLarge, status)
			}
			get()
			// The actual stream can grow after the metadata was read.
			require.NoError(t, afero.WriteFile(fs, path, make([]byte, info.Size), 0600))
			info.Size = 1
			get()
		})
	}
}

func checkSRTConversion(t *testing.T, name string) {
	fs := afero.NewMemMapFs()
	path := "/" + name
	const content = "1\n" +
		"00:00:01,000 --> 00:00:02,000\n" +
		"First<br>Second<BR/>Third<br />Fourth\n\n"

	if err := afero.WriteFile(fs, path, []byte(content), 0o644); err != nil {
		t.Fatalf("failed to write subtitle: %v", err)
	}
	info, err := fs.Stat(path)
	if err != nil {
		t.Fatalf("failed to stat subtitle: %v", err)
	}

	file := &files.FileInfo{
		Fs:      fs,
		Path:    path,
		Name:    name,
		Size:    info.Size(),
		ModTime: info.ModTime(),
	}
	req := httptest.NewRequest(http.MethodGet, "/api/subtitle"+path+"?inline=true", http.NoBody)
	rec := httptest.NewRecorder()

	status, err := subtitleFileHandler(rec, req, file)
	if err != nil {
		t.Fatalf("subtitleFileHandler returned error: %v", err)
	}
	if status != 0 {
		t.Fatalf("subtitleFileHandler status = %d, want 0", status)
	}

	body := rec.Body.String()
	if strings.Contains(body, "FirstSecond") {
		t.Fatalf("WebVTT output collapsed SRT <br> tags: %q", body)
	}
	if !strings.Contains(body, "First\nSecond\nThird\nFourth") {
		t.Fatalf("WebVTT output = %q, want converted SRT <br> tags as line breaks", body)
	}
}
