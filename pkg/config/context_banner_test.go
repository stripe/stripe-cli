package config

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/keyring"
)

func setupBannerProfile(t *testing.T) *Profile {
	t.Helper()

	profilesFile := filepath.Join(t.TempDir(), "config.toml")
	contents := "[default]\n" +
		"account_id = 'acct_sandbox'\n" +
		"display_name = 'My Sandbox'\n"
	require.NoError(t, os.WriteFile(profilesFile, []byte(contents), 0600))

	oldKeyRing := KeyRing
	KeyRing = keyring.NewMemoryStore(nil)
	c := &Config{LogLevel: "info", ProfilesFile: profilesFile, Profile: Profile{ProfileName: "default"}}
	c.InitConfig()
	t.Cleanup(func() {
		KeyRing = oldKeyRing
		viper.Reset()
		printActiveContextOnce = sync.Once{}
	})

	p := &Profile{ProfileName: "default"}
	require.NoError(t, KeyRing.Set(p.KeyringKey(UATKeychainItemKey), []byte("oak_test"), ""))
	require.NoError(t, p.SaveActiveContext("acct_sandbox", false))
	printActiveContextOnce = sync.Once{}
	return p
}

func TestPrintContextBannerActiveContextShowsDisplayName(t *testing.T) {
	p := setupBannerProfile(t)

	out := captureStderr(t, func() {
		p.PrintContextBanner(&ActiveContext{AccountID: "acct_sandbox", Livemode: false}, "")
	})

	require.Contains(t, out, "Running in My Sandbox · sandbox (acct_sandbox)")
}

func TestPrintContextBannerOtherContextShowsOnlyAccountID(t *testing.T) {
	p := setupBannerProfile(t)

	out := captureStderr(t, func() {
		p.PrintContextBanner(&ActiveContext{AccountID: "acct_live", Livemode: true}, "")
	})

	require.Contains(t, out, "Running in acct_live · live\n")
	require.NotContains(t, out, "My Sandbox")
}

func TestPrintContextBannerUsesGivenName(t *testing.T) {
	p := setupBannerProfile(t)

	out := captureStderr(t, func() {
		p.PrintContextBanner(&ActiveContext{AccountID: "acct_live", Livemode: true}, "My Business")
	})

	require.Contains(t, out, "Running in My Business · live (acct_live)")
}
