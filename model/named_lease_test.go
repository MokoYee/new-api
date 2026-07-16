package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNamedLeaseSerializesOwnersAndAllowsExpiredTakeover(t *testing.T) {
	ctx := context.Background()
	name := "resource:test-named-lease"
	require.NoError(t, DB.Where("type = ?", name).Delete(&SystemTaskLock{}).Error)

	locked, err := AcquireNamedLease(ctx, name, "owner-a", time.Minute)
	require.NoError(t, err)
	assert.True(t, locked)
	locked, err = RenewNamedLease(ctx, name, "owner-a", time.Minute)
	require.NoError(t, err)
	assert.True(t, locked)
	locked, err = AcquireNamedLease(ctx, name, "owner-b", time.Minute)
	require.NoError(t, err)
	assert.False(t, locked)

	require.NoError(t, DB.Model(&SystemTaskLock{}).Where("type = ?", name).Update("locked_until", 1).Error)
	locked, err = AcquireNamedLease(ctx, name, "owner-b", time.Minute)
	require.NoError(t, err)
	assert.True(t, locked)

	locked, err = RenewNamedLease(ctx, name, "owner-a", time.Minute)
	require.NoError(t, err)
	assert.False(t, locked)
	require.NoError(t, ReleaseNamedLease(ctx, name, "owner-b"))
}

func TestNamedLeaseHashesLongOwnerToSchemaBoundedToken(t *testing.T) {
	ctx := context.Background()
	name := "resource:test-long-owner"
	owner := "intraday:" + strings.Repeat("kubernetes-pod-name-", 10)
	require.NoError(t, DB.Where("type = ?", name).Delete(&SystemTaskLock{}).Error)

	locked, err := AcquireNamedLease(ctx, name, owner, time.Minute)
	require.NoError(t, err)
	assert.True(t, locked)
	var stored SystemTaskLock
	require.NoError(t, DB.Where("type = ?", name).First(&stored).Error)
	assert.Len(t, stored.TaskID, 64)
	assert.Len(t, stored.LockedBy, 64)
	assert.NotContains(t, stored.TaskID, "kubernetes")

	locked, err = RenewNamedLease(ctx, name, owner, time.Minute)
	require.NoError(t, err)
	assert.True(t, locked)
	require.NoError(t, ReleaseNamedLease(ctx, name, owner))
}

func TestNamedLeaseRejectsNonPositiveTTL(t *testing.T) {
	locked, err := AcquireNamedLease(context.Background(), "resource:test-invalid-ttl", "owner", 0)
	assert.Error(t, err)
	assert.False(t, locked)
}
