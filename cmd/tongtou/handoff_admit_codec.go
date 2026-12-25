package main

import (
	"encoding/json"
	"errors"
	"os"
	"strconv"
)

func itoa(n int) string { return strconv.Itoa(n) }

func protocolJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, evidenceGapErr("delivery record encode failed")
	}
	return append(raw, '\n'), nil
}

func decodeDeliveryRecord(raw []byte) (deliveryRecord, error) {
	var rec deliveryRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return deliveryRecord{}, evidenceGapErr("delivery record unreadable")
	}
	return rec, nil
}

func osCreateFlags() int { return os.O_WRONLY | os.O_CREATE | os.O_TRUNC }

func joinClose(werr error, f *os.File) error {
	return errors.Join(werr, f.Sync(), f.Close())
}
