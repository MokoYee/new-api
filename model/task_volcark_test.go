package model

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGenerateVolcArkTaskIDMatchesPublicContract(t *testing.T) {
	taskID := GenerateVolcArkTaskID()
	assert.Regexp(t, regexp.MustCompile(`^cgt-[0-9]{14}-[a-z0-9]{5}$`), taskID)
}
