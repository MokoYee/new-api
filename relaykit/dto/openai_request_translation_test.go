package dto

import (
	"testing"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/require"
)

func TestGeneralOpenAIRequestPreservesTranslationOptions(t *testing.T) {
	const options = `{
		"source_lang":"auto",
		"target_lang":"English",
		"terms":[{"source":"生物传感器","target":"biological sensor"}],
		"tm_list":[{"source":"原文","target":"translation memory"}],
		"domains":"IT"
	}`
	input := []byte(`{
		"model":"qwen-mt-plus",
		"messages":[{"role":"user","content":"我看到这个视频后没有笑"}],
		"translation_options":` + options + `
	}`)

	var request GeneralOpenAIRequest
	require.NoError(t, kitutil.Unmarshal(input, &request))
	require.JSONEq(t, options, string(request.TranslationOptions))

	encoded, err := kitutil.Marshal(request)
	require.NoError(t, err)

	var roundTrip GeneralOpenAIRequest
	require.NoError(t, kitutil.Unmarshal(encoded, &roundTrip))
	require.JSONEq(t, options, string(roundTrip.TranslationOptions))
}
