package util

import (
	"crypto/subtle"

	"github.com/turbot/pipe-fittings/v2/perr"
	"github.com/turbot/pipe-fittings/v2/utils"
)

func CalculateHash(s, salt string) (string, error) {
	return utils.Base36Hash(s+salt, 13)
}

// HashEqual compares two hashes in constant time
func HashEqual(expected, actual string) bool {
	return subtle.ConstantTimeCompare([]byte(expected), []byte(actual)) == 1
}

func CalculateHashFromGlobalSalt(s string) (string, error) {
	globalSalt, err := GetGlobalSalt()
	if err != nil {
		return "", perr.InternalWithMessage("unable to obtain global salt")
	}

	hashedValue, err := utils.Base36Hash(s+globalSalt, 13)
	if err != nil {
		return "", perr.InternalWithMessage("unable to calculate hash")
	}

	return hashedValue, nil
}
