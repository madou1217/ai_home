//go:build !darwin

package sessioninventory

import "context"

func processChildren(ctx context.Context) map[int][]int { return psChildren(ctx) }
