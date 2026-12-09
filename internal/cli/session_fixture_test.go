package cli

import (
	"testing"

	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
)

// saveTestDownloadSession gives the account pool an account to start from.
// Shell and list tests build page clients by hand and never sign in, so the
// session a download reads would otherwise be missing.
func saveTestDownloadSession(t *testing.T) {
	t.Helper()
	if err := config.SaveSession(config.Session{
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "fixture"},
		Domain:  "https://z-lib.gd",
		Mode:    string(zlib.ClientModeEAPI),
	}); err != nil {
		t.Fatal(err)
	}
}
