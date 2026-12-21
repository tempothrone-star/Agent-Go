package memory

import "testing"

func BenchmarkLRUSetGet(b *testing.B) {
	l := NewLRU(64<<20, func(k, v string) int64 { return int64(len(v)) }, nil)
	val := stringsRepeat("x", 256)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := "k" + itoa(i%10000)
		l.Set(key, val)
		l.Get(key)
	}
}

func stringsRepeat(s string, n int) string {
	out := make([]byte, 0, len(s)*n)
	for i := 0; i < n; i++ {
		out = append(out, s...)
	}
	return string(out)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [16]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
