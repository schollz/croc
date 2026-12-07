package pakekey

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

const PQSupportFeature = "pake-pq-v3"
const pqUpgradePrefix = "pq-upgrade-"

// PQUpgradeFeature binds the backwards-compatible SPAKE2 offer and the fixed
// PQ selection into frame 1 of the final, mutually confirmed PQ transcript.
// PQFrame carries the original message fields without reserializing its payload.
func PQUpgradeFeature(offer PQFrame) (string, error) {
	if offer.Version != ProtocolVersion || offer.Step != 0 || offer.Suite != "" || len(offer.Payload) == 0 || len(offer.Payload) > 4096 || len(offer.Nonce) == 0 || len(offer.Nonce) > 16 || len(offer.Features) > 32 {
		return "", errors.New("invalid PAKE capability offer")
	}
	capable := false
	for _, s := range offer.Features {
		if len(s) == 0 || len(s) > 64 {
			return "", errors.New("invalid PAKE capability feature")
		}
		for _, b := range []byte(s) {
			if b < 0x21 || b > 0x7e {
				return "", errors.New("invalid PAKE capability feature")
			}
		}
		if strings.HasPrefix(s, pqUpgradePrefix) {
			return "", errors.New("unexpected PQ upgrade binding in capability offer")
		}
		capable = capable || s == PQSupportFeature
	}
	if !capable {
		return "", errors.New("peer does not advertise PQ support")
	}
	selection := frame([]byte("pake-select"), pqInt(PQProtocolVersion), []byte(PQSuite))
	digest := sha256.Sum256(frame([]byte("croc/pq/upgrade/v3"), offer.transcript(), selection))
	return pqUpgradePrefix + base64.RawURLEncoding.EncodeToString(digest[:]), nil
}
func ValidatePQUpgrade(features []string, expected string) error {
	found := false
	for _, s := range features {
		if strings.HasPrefix(s, pqUpgradePrefix) {
			if found || expected == "" || s != expected {
				return errors.New("PQ capability transcript changed")
			}
			found = true
		}
	}
	if (expected != "") != found {
		return errors.New("missing PQ capability transcript binding")
	}
	return nil
}
