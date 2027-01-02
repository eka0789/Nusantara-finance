package hasura

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
)

func TestWriteActionErrorSanitizesResetDeliveryDetails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &Handler{log: zerolog.Nop()}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	h.writeActionError(c, "requestPasswordReset", fmt.Errorf("%w: smtp auth failed password=super-secret", identity.ErrResetDelivery))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "super-secret") || strings.Contains(body, "smtp auth failed") {
		t.Fatalf("transport error leaked to client: %s", body)
	}
	if !strings.Contains(body, "reset_delivery_failed") || !strings.Contains(body, "password reset delivery failed") {
		t.Fatalf("unexpected safe error body: %s", body)
	}
}
