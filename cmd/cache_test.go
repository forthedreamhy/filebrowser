package cmd

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestPreviewCacheOptions(t *testing.T) {
	v := viper.New()
	require.NoError(t, v.BindPFlags(rootCmd.Flags()))
	v.Set("cacheDir", t.TempDir())
	require.Equal(t, int64(1024), v.GetInt64("cacheMaxSizeMB"))
	require.Equal(t, "720h", v.GetString("cacheMaxAge"))
	cache, err := openPreviewCache(v)
	require.NoError(t, err)
	require.NoError(t, cache.Close())

	v.SetEnvPrefix("FB")
	v.SetEnvKeyReplacer(strings.NewReplacer(generateEnvKeyReplacements(rootCmd)...))
	v.AutomaticEnv()
	t.Setenv("FB_CACHE_MAX_SIZE_MB", "1")
	t.Setenv("FB_CACHE_MAX_AGE", "2h")
	require.Equal(t, "2h", v.GetString("cacheMaxAge"))
	cache, err = openPreviewCache(v)
	require.NoError(t, err)
	defer cache.Close()
	require.NoError(t, cache.Store(t.Context(), "large", make([]byte, 1<<20+1)))
	_, found, err := cache.Load(t.Context(), "large")
	require.NoError(t, err)
	require.False(t, found)
	for _, value := range []string{"-1", "0", "invalid", "8796093022208"} {
		v.Set("cacheMaxSizeMB", value)
		_, err = openPreviewCache(v)
		require.ErrorContains(t, err, "cacheMaxSizeMB")
	}
	v.Set("cacheMaxSizeMB", 64)
	for _, value := range []string{"0", "-1h", "invalid"} {
		v.Set("cacheMaxAge", value)
		_, err = openPreviewCache(v)
		require.ErrorContains(t, err, "cacheMaxAge")
	}
}
