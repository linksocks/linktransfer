package croc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReservationRecordSizeMatchesJSON(t *testing.T) {
	for _, record := range []reservedDestination{
		{Name: []byte("payload.bin")},
		{Name: []byte("nested"), Directory: true},
		{Name: []byte{0, 0xff, 'x'}, Directory: true, CreatedToken: "0123456789abcdef0123456789abcdef"},
	} {
		data, err := json.Marshal([]reservedDestination{record})
		if err != nil {
			t.Fatal(err)
		}
		got := int64(1+len(reservationMagic)+2) + reservationRecordSize(string(record.Name), record.Directory, record.CreatedToken)
		want := int64(1 + len(reservationMagic) + len(data))
		if got != want {
			t.Fatalf("reservationRecordSize() = %d, want %d for %+v", got, want, record)
		}
	}
}

func reservationFixture(t *testing.T, payload string) *os.File {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "reservation-")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte{0}); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if _, err := file.Write([]byte(reservationMagic)); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if _, err := file.WriteString(payload); err != nil {
		file.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func TestReadReservationRejectsUnsafeRecordNames(t *testing.T) {
	payload, err := json.Marshal([]reservedDestination{{Name: []byte("../outside"), Directory: true, CreatedToken: "0123456789abcdef0123456789abcdef"}})
	if err != nil {
		t.Fatal(err)
	}
	_, recognized, err := readReservation(reservationFixture(t, string(payload)))
	if !recognized || err == nil {
		t.Fatalf("unsafe reservation name was not rejected: recognized=%v err=%v", recognized, err)
	}
}

func TestReadReservationRejectsMalformedCreatedDirectoryToken(t *testing.T) {
	payload, err := json.Marshal([]reservedDestination{{Name: []byte("nested"), Directory: true, CreatedToken: "../outside"}})
	if err != nil {
		t.Fatal(err)
	}
	_, recognized, err := readReservation(reservationFixture(t, string(payload)))
	if !recognized || err == nil {
		t.Fatalf("malformed created-directory token was not rejected: recognized=%v err=%v", recognized, err)
	}
}

func TestReadReservationRejectsNullPayload(t *testing.T) {
	_, recognized, err := readReservation(reservationFixture(t, "null"))
	if !recognized || err == nil {
		t.Fatalf("null reservation payload was not rejected: recognized=%v err=%v", recognized, err)
	}
}

func TestReadReservationAcceptsValidCreatedDirectoryRecord(t *testing.T) {
	payload, err := json.Marshal([]reservedDestination{{Name: []byte("nested"), Directory: true, CreatedToken: "0123456789abcdef0123456789abcdef"}})
	if err != nil {
		t.Fatal(err)
	}
	records, recognized, err := readReservation(reservationFixture(t, string(payload)))
	if err != nil || !recognized || len(records) != 1 || string(records[0].Name) != "nested" {
		t.Fatalf("valid reservation record was rejected: records=%+v recognized=%v err=%v", records, recognized, err)
	}
}

func TestReadReservationRejectsOversizedRecordBeforeDecoding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reservation.lock")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte{0}, 0); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte(reservationMagic), 1); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Truncate(maxReservationBytes + 1); err != nil {
		file.Close()
		t.Fatal(err)
	}

	_, recognized, err := readReservation(file)
	closeErr := file.Close()
	if !recognized {
		t.Fatal("reservation magic was not recognized")
	}
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized reservation was not rejected by the size limit: %v", err)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
}
