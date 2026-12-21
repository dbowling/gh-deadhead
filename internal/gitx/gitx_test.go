package gitx

import "testing"

func TestVersion(t *testing.T) {
	v, err := ParseVersion("git version 2.39.3 (Apple Git-146)")
	if err != nil || v != [3]int{2, 39, 3} {
		t.Fatalf("got %v %v", v, err)
	}
	if !VersionAtLeast([3]int{2, 38, 0}, [3]int{2, 38, 0}) || VersionAtLeast([3]int{2, 37, 9}, [3]int{2, 38, 0}) {
		t.Fatal("compare wrong")
	}
	if _, err := ParseVersion("nope"); err == nil {
		t.Fatal("want error")
	}
}
