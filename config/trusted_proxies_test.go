package config

import (
	"strings"
	"testing"

	v2 "github.com/datarhei/core/v16/config/v2"
	"github.com/datarhei/core/v16/config/vars"
	"github.com/datarhei/core/v16/io/fs"

	"github.com/stretchr/testify/require"
)

func TestTrustedProxies(t *testing.T) {
	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	_, _, err = memfs.WriteFileReader("./mime.types", strings.NewReader("xxxxx"), -1)
	require.NoError(t, err)

	_, _, err = memfs.WriteFileReader("/bin/ffmpeg", strings.NewReader("xxxxx"), -1)
	require.NoError(t, err)

	cfg := New(memfs)

	require.Empty(t, cfg.API.TrustedProxies)

	value, err := cfg.Get("api.trusted_proxies")
	require.NoError(t, err)
	require.Equal(t, "(empty)", value)

	err = cfg.Set("api.trusted_proxies", "127.0.0.1/32,2001:db8::/32")
	require.NoError(t, err)
	require.Equal(t, []string{"127.0.0.1/32", "2001:db8::/32"}, cfg.API.TrustedProxies)

	cfg.Validate(true)
	require.False(t, cfg.HasErrors())

	clone := cfg.Clone()
	require.Equal(t, cfg.API.TrustedProxies, clone.API.TrustedProxies)

	cfg.API.TrustedProxies[0] = "10.0.0.0/8"
	require.Equal(t, []string{"127.0.0.1/32", "2001:db8::/32"}, clone.API.TrustedProxies)

	// Plain addresses aren't accepted
	cfg.API.TrustedProxies = []string{"127.0.0.1"}
	cfg.Validate(true)
	require.True(t, cfg.HasErrors())

	names := []string{}
	cfg.Messages(func(level string, v vars.Variable, message string) {
		if level == "error" {
			names = append(names, v.Name)
		}
	})
	require.Equal(t, []string{"api.trusted_proxies"}, names)
}

func TestTrustedProxiesUpgradeDowngrade(t *testing.T) {
	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	v2cfg := v2.New(memfs)
	v2cfg.API.ReadOnly = true
	v2cfg.API.Access.HTTP.Allow = []string{"10.0.0.0/16"}
	v2cfg.API.Auth.Enable = true
	v2cfg.API.Auth.Username = "foo"

	v3cfg, err := UpgradeV2ToV3(&v2cfg.Data, memfs)
	require.NoError(t, err)

	require.True(t, v3cfg.API.ReadOnly)
	require.Equal(t, []string{"10.0.0.0/16"}, v3cfg.API.Access.HTTP.Allow)
	require.True(t, v3cfg.API.Auth.Enable)
	require.Equal(t, "foo", v3cfg.API.Auth.Username)
	require.Empty(t, v3cfg.API.TrustedProxies)
	require.Equal(t, "X-Forwarded-For", v3cfg.API.TrustedProxiesHeader)

	v3cfg.API.TrustedProxies = []string{"127.0.0.1/32"}

	v2data, err := DowngradeV3toV2(v3cfg)
	require.NoError(t, err)

	require.True(t, v2data.API.ReadOnly)
	require.Equal(t, []string{"10.0.0.0/16"}, v2data.API.Access.HTTP.Allow)
	require.True(t, v2data.API.Auth.Enable)
	require.Equal(t, "foo", v2data.API.Auth.Username)
}

func TestTrustedProxiesHeader(t *testing.T) {
	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	_, _, err = memfs.WriteFileReader("./mime.types", strings.NewReader("xxxxx"), -1)
	require.NoError(t, err)

	_, _, err = memfs.WriteFileReader("/bin/ffmpeg", strings.NewReader("xxxxx"), -1)
	require.NoError(t, err)

	cfg := New(memfs)

	require.Equal(t, "X-Forwarded-For", cfg.API.TrustedProxiesHeader)

	for _, header := range []string{"X-Real-IP", "x-real-ip", "CF-Connecting-IP", "True-Client-IP"} {
		err = cfg.Set("api.trusted_proxies_header", header)
		require.NoError(t, err)
		require.Equal(t, header, cfg.API.TrustedProxiesHeader)

		cfg.Validate(true)
		require.False(t, cfg.HasErrors(), header)
	}

	clone := cfg.Clone()
	require.Equal(t, cfg.API.TrustedProxiesHeader, clone.API.TrustedProxiesHeader)

	for _, header := range []string{"", "X Real IP", "X-Real-IP:", "X-Real-IP\n", "Ä"} {
		cfg.API.TrustedProxiesHeader = header
		cfg.Validate(true)
		require.True(t, cfg.HasErrors(), header)

		names := []string{}
		cfg.Messages(func(level string, v vars.Variable, message string) {
			if level == "error" {
				names = append(names, v.Name)
			}
		})
		require.Equal(t, []string{"api.trusted_proxies_header"}, names, header)
	}
}
