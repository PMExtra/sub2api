package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRetiredScheduledQualityOptions(t *testing.T) {
	for _, field := range []string{"quality_check", "pause_on_degradation"} {
		for _, enabled := range []string{"true", "false"} {
			for _, req := range []any{&createScheduledTestPlanRequest{}, &updateScheduledTestPlanRequest{}} {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				body := `{"account_id":7,"cron_expression":"0 * * * *","` + field + `":` + enabled + `}`
				ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
				err := ctx.ShouldBindJSON(req)
				if enabled == "true" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
			}
		}
	}
}

type qualityAccountRepo struct {
	service.AccountRepository
}

func (qualityAccountRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	return &service.Account{ID: id, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}, nil
}

func TestQualityUnsupportedAccountReason(t *testing.T) {
	handler := &AccountHandler{
		accountTestService: service.NewAccountTestService(qualityAccountRepo{}, nil, nil, nil, nil, nil, nil, nil),
	}
	router := gin.New()
	router.POST("/accounts/:id/quality-check", handler.CheckQuality)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/accounts/7/quality-check", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	var body struct{ Reason string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "QUALITY_UNSUPPORTED", body.Reason)
}
