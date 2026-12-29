package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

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
