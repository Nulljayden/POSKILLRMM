//go:build !windows

package agent

import "context"

func RunAsService(run func(ctx context.Context)) bool { return false }
