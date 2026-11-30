package agent

import (
	"context"
	"net/http"
)

func newReq(ctx context.Context, method, url string) (*http.Request, error) {
	return http.NewRequestWithContext(ctx, method, url, nil)
}
