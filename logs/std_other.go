//go:build !unix

package logs

import "os"

// std is nothing where the system cannot point stdout and stderr elsewhere.
type std struct{}

// takeStd leaves stdout and stderr as they are where the system cannot point them elsewhere.
func takeStd(*File) (*std, error) { return &std{}, nil }

func (*std) release(*os.File) {}

func (*std) wait() {}
