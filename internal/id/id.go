package id

import "crypto/rand"

// alphabet is the 62-character base62 charset, in the same order as the
// source repo's id.ts (digits, lowercase, uppercase).
const alphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// GenerateID returns prefix + "_" + 24 random base62 characters.
// The caller guarantees prefix is "msg" or "ses".
//
// Each character is produced by crypto/rand rejection sampling: read 1 byte
// and accept it only when v < 256-(256%62) == 248, then index with v%62.
// 248 is divisible by 62 (248/62 == 4), so every character is exactly
// equiprobable — no modulo bias (D19/F11).
func GenerateID(prefix string) string {
	body := make([]byte, 24)
	buf := make([]byte, 1)
	for i := range body {
		for {
			if _, err := rand.Read(buf); err != nil {
				panic("crypto/rand: " + err.Error())
			}
			v := buf[0]
			if v < 248 { // 256 - (256 % 62)
				body[i] = alphabet[v%62]
				break
			}
		}
	}
	return prefix + "_" + string(body)
}
