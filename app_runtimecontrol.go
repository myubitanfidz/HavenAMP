//go:build windows

package main

import (
	"context"

	"havenamp/internal/runtimecontrol"
)

// ValidateNginxConfig menjalankan pra-validasi `nginx -t` secara read-only tanpa mengganggu Nginx aktif.
func (a *App) ValidateNginxConfig() (runtimecontrol.NginxValidationResult, error) {
	s, err := a.snapshot()
	if err != nil {
		return runtimecontrol.NginxValidationResult{}, err
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	if a.nginxValidateFn != nil {
		return a.nginxValidateFn(ctx, s)
	}
	if s.nginx != nil {
		return s.nginx.ValidateConfig(ctx)
	}
	return runtimecontrol.ValidateNginxConfig(ctx, s.paths.NginxBinary(), s.paths.Root, s.paths.NginxConfFile())
}
