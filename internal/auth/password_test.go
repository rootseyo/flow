package auth

import "testing"

func TestPasswordEncoding(t *testing.T) {
	const password = "integration-passphrase"
	first, second := Hash(password), Hash(password)
	if first == second || !Verify(password, first) {
		t.Fatal("salt or verification failure")
	}
	for _, candidate := range []string{"", first + "x", "$argon2id$v=19$m=0", hashPrefix + "AA$AA"} {
		if Verify(password, candidate) {
			t.Fatal("malformed hash accepted")
		}
	}
	if Verify("incorrect", first) {
		t.Fatal("wrong password accepted")
	}
}
