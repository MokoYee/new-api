/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupVideoVisualValidationTestDB(t *testing.T) {
	t.Helper()
	originalDB := DB
	originalType := common.MainDatabaseType()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&VideoVisualValidationSession{}, &VideoAssetGroup{}, &VisualValidationWhitelistUser{}))
	DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		DB = originalDB
		common.SetMainDatabaseType(originalType)
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})
}

func TestVisualValidationLandingMappingIsOpaqueAndExpires(t *testing.T) {
	setupVideoVisualValidationTestDB(t)
	const bytedToken = "landing-byted-token"
	const accessToken = "landing-access-token"
	session := &VideoVisualValidationSession{UserID: 7, TokenID: 8, ChannelID: 9, Provider: VideoAssetProviderSeedanceBearer, ProjectName: VideoAssetDefaultProjectName, ExpiresAt: common.GetTimestamp() + 60}
	require.NoError(t, InsertVideoVisualValidationSession(session, bytedToken))
	require.NoError(t, SetVisualValidationLandingMapping(session.TokenID, bytedToken, "https://verify.example.com/kyc?uid=keep", accessToken))
	assert.NotEqual(t, accessToken, session.AccessTokenHash)
	kycURL, found, err := GetVisualValidationLandingKYCURL(accessToken, common.GetTimestamp())
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "https://verify.example.com/kyc?uid=keep", kycURL)
	_, found, err = GetVisualValidationLandingKYCURL(accessToken, common.GetTimestamp()+61)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestVideoVisualValidationSessionHashesTokenAndRegistersLivenessGroup(t *testing.T) {
	setupVideoVisualValidationTestDB(t)
	const bytedToken = "vvs-secret-session-token"
	session := &VideoVisualValidationSession{
		UserID: 7, TokenID: 8, ChannelID: 9, Provider: VideoAssetProviderSeedanceBearer,
		ProjectName: VideoAssetDefaultProjectName, ExpiresAt: common.GetTimestamp() + 1800,
	}

	require.NoError(t, InsertVideoVisualValidationSession(session, bytedToken))
	assert.NotEqual(t, bytedToken, session.BytedTokenHash)
	var rawSession VideoVisualValidationSession
	require.NoError(t, DB.First(&rawSession, session.ID).Error)
	assert.NotContains(t, rawSession.BytedTokenHash, bytedToken)

	_, found, err := GetVideoVisualValidationSession(99, bytedToken)
	require.NoError(t, err)
	assert.False(t, found)

	groupID, err := CompleteVideoVisualValidationSession(8, bytedToken, "group-liveness-public", "group-liveness-upstream")
	require.NoError(t, err)
	assert.Equal(t, "group-liveness-public", groupID)
	replayedGroupID, err := CompleteVideoVisualValidationSession(8, bytedToken, "group-other-public", "group-other-upstream")
	require.NoError(t, err)
	assert.Equal(t, groupID, replayedGroupID)

	group, found, err := GetVideoAssetGroupByTokenAndPublicID(8, groupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetGroupTypeLivenessFace, group.GroupType)
	assert.Equal(t, VideoAssetProviderSeedanceBearer, group.Provider)
	assert.Equal(t, 9, group.ChannelID)
	assert.Equal(t, "group-liveness-upstream", group.UpstreamGroupID)

	conflictingSession := &VideoVisualValidationSession{
		UserID: 7, TokenID: 8, ChannelID: 9, Provider: VideoAssetProviderSeedanceBearer,
		ProjectName: VideoAssetDefaultProjectName, ExpiresAt: common.GetTimestamp() + 1800,
	}
	require.NoError(t, InsertVideoVisualValidationSession(conflictingSession, "vvs-conflicting-session"))
	_, err = CompleteVideoVisualValidationSession(8, "vvs-conflicting-session", groupID, "group-different-upstream")
	require.ErrorContains(t, err, "binding conflicts")

	expired := &VideoVisualValidationSession{
		UserID: 7, TokenID: 8, ChannelID: 9, Provider: VideoAssetProviderSeedanceBearer,
		ProjectName: VideoAssetDefaultProjectName, ExpiresAt: common.GetTimestamp() - 3600,
	}
	require.NoError(t, InsertVideoVisualValidationSession(expired, "vvs-expired-cleanup"))
	deleted, err := DeleteExpiredVideoVisualValidationSessions(common.GetTimestamp()-1800, 100)
	require.NoError(t, err)
	assert.EqualValues(t, 1, deleted)
}
