package croc

import (
	"encoding/json"
	"fmt"

	"github.com/schollz/croc/v11/src/comm"
	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/pakekey"
	"github.com/schollz/pake/v3"
)

// requestLocalIPs proves that a sender knows the code before a candidate relay
// is selected. An authenticated empty endpoint list is also a valid proof.
func (c *Client) requestLocalIPs(conn *comm.Comm, readFrame func(*comm.Comm) ([]byte, error)) (ips []string, err error) {
	var A *pake.Pake
	var data []byte
	A, err = pakekey.Init(
		[]byte(c.pakePassphrase),
		0,
		c.Options.Curve,
		pakekey.PurposeLocalProbe,
		c.Options.RoomName,
	)
	if err != nil {
		return nil, err
	}
	initiator := A.Bytes()
	dataMessage := SimpleMessage{
		Bytes:   initiator,
		Kind:    "pake1",
		Version: pakekey.ProtocolVersion,
		Curve:   c.Options.Curve,
	}
	data, _ = json.Marshal(dataMessage)
	if err = conn.Send(data); err != nil {
		log.Errorf("dataMessage send error: %v", err)
		return
	}
	data, err = readFrame(conn)
	if err != nil {
		return
	}
	err = json.Unmarshal(data, &dataMessage)
	if err != nil || dataMessage.Kind != "pake2" {
		log.Debugf("received invalid local PAKE response (%d bytes)", len(data))
		return nil, fmt.Errorf("dataMessage %s pake failed", ipRequest)
	}
	if dataMessage.Version != pakekey.ProtocolVersion {
		return nil, incompatiblePakeVersionError{got: dataMessage.Version}
	}
	if dataMessage.Curve != c.Options.Curve {
		return nil, fmt.Errorf("local PAKE curve changed from %s to %s", c.Options.Curve, dataMessage.Curve)
	}
	if len(dataMessage.Bytes2) != pakekey.SaltSize {
		return nil, fmt.Errorf("invalid local PAKE salt length %d", len(dataMessage.Bytes2))
	}
	err = A.Update(dataMessage.Bytes)
	if err != nil {
		return
	}
	var sharedKey []byte
	sharedKey, err = A.SessionKey()
	if err != nil {
		return
	}
	keys, err := pakekey.Derive(sharedKey, pakekey.Context{
		Purpose:   pakekey.PurposeLocalProbe,
		Room:      c.Options.RoomName,
		Curve:     c.Options.Curve,
		Initiator: initiator,
		Responder: dataMessage.Bytes,
		Salt:      dataMessage.Bytes2,
	})
	if err != nil {
		return nil, err
	}
	kA := keys.EncryptionKey

	// secure ipRequest
	data, err = encryptLocalProbePayload(kA, ipRequest)
	if err != nil {
		return
	}
	log.Debug("sending ips?")
	if err = conn.Send(data); err != nil {
		log.Errorf("ips send error: %v", err)
		return
	}
	data, err = readFrame(conn)
	if err != nil {
		return
	}
	data, err = decryptLocalProbePayload(kA, data)
	if err != nil {
		return
	}
	log.Debugf("received encrypted local endpoint list (%d bytes)", len(data))
	if err = json.Unmarshal(data, &ips); err != nil {
		log.Debugf("ips unmarshal error: %v", err)
	}
	return
}
