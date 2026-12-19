package management

import (
	"os"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	// Upstream's api-call tests send $TOKEN$ to plain-HTTP httptest servers on 127.0.0.1.
	apiCallTokenToLoopbackForTest = true
	os.Exit(m.Run())
}
