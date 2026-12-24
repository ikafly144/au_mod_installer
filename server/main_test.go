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

func TestRealMain_BootstrapAdminValidation(t *testing.T) {
	ctx := context.Background()
	err := realMain(ctx, []string{"bootstrap-admin", "--revoke-existing"})
	assert.ErrorContains(t, err, "--revoke-existing requires --reissue")

	err = realMain(ctx, []string{"bootstrap-admin", "--account-id", "acc-1"})
	assert.ErrorContains(t, err, "--account-id requires --reissue")
}
