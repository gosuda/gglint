//go:build !linux

package cli

import (
	"context"

	"github.com/gosuda/gglint/internal/driver"
	"github.com/gosuda/gglint/internal/finding"
)

func (s *session) vet(ctx context.Context, inv driver.Invocation) ([]finding.Finding, error) {
	findings, _, err := driver.Vet(ctx, inv)
	return findings, err
}
