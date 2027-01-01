//go:build !windows

package main

import "context"

func serve(work func(context.Context) error) error {
	return attend(work)
}
