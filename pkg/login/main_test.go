package login

import (
	"os"
	"testing"

	zkr "github.com/zalando/go-keyring"
)

func TestMain(m *testing.M) {
	zkr.MockInit()
	// Most tests here point the access base URL straight at an httptest server.
	AllowLoopbackAccessSrvForTesting()
	os.Exit(m.Run())
}
