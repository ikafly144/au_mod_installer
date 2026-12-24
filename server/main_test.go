package main

import (
	"context"
	"flag"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRealMain_HelpReturnsErrHelp(t *testing.T) {
	ctx := context.Background()
	for _, args := range [][]string{
		{"-h"},
		{"migrate", "-h"},
		{"bootstrap-admin", "-h"},
	} {
		err := realMain(ctx, args)
		assert.ErrorIs(t, err, flag.ErrHelp, "args=%v", args)
	}
}
