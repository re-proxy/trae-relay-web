package main

import (
	"strings"
	"testing"
)

func TestDeviceID15Shape(t *testing.T) {
	acc := Account{ID: "acc", UserID: "3753108912225017", DeviceID: randomID(), MachineID: strings.Repeat("a", 128)}
	first := deviceID15(acc)
	if len(first) != 15 || !isDigits(first) {
		t.Fatalf("device id %q is not 15 digits", first)
	}
	if again := deviceID15(acc); again != first {
		t.Fatalf("device id is not stable: %q then %q", first, again)
	}
	if first == checkinDeviceID(acc.UserID) {
		t.Fatal("chat device id must not reuse the check-in identity")
	}
	kept := Account{UserID: "u", DeviceID: "123456789012345"}
	if got := deviceID15(kept); got != "123456789012345" {
		t.Fatalf("an already client shaped device id must be kept, got %q", got)
	}
	// Accounts without a user id still need distinct identities.
	if deviceID15(Account{ID: "a1"}) == deviceID15(Account{ID: "a2"}) {
		t.Fatal("accounts without a user id must not share a device id")
	}
}

func TestMachineID64Shape(t *testing.T) {
	acc := Account{UserID: "u", DeviceID: randomID(), MachineID: strings.Repeat("b", 128)}
	got := machineID64(acc)
	if len(got) != 64 || !isHex(got) {
		t.Fatalf("machine id %q is not 64 hex characters", got)
	}
	if again := machineID64(acc); again != got {
		t.Fatalf("machine id is not stable: %q then %q", got, again)
	}
	kept := Account{UserID: "u", MachineID: strings.Repeat("c", 64)}
	if got := machineID64(kept); got != strings.Repeat("c", 64) {
		t.Fatalf("an already client shaped machine id must be kept, got %q", got)
	}
}
