package main
import "testing"
var ci4Runs int
func TestCI4OneInTen(t *testing.T) {
 ci4Runs++
 if ci4Runs % 10 == 0 { t.Fatal("deliberate one-in-ten acceptance failure") }
}
