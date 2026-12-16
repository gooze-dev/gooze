package adapter

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestUnifiedDiffer(t *testing.T) {
	original := []byte("package main\n\nfunc foo() {\n\treturn 3 + 5\n}")
	mutated := []byte("package main\n\nfunc foo() {\n\treturn 3 - 5\n}")

	want := "--- original\n+++ mutated\n@@ -1,5 +1,5 @@\n package main\n \n func foo() {\n-\treturn 3 + 5\n+\treturn 3 - 5\n }\n"

	got := string(NewUnifiedDiffer().Diff(original, mutated))
	if got != want {
		t.Fatalf("diff mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestUnifiedDiffer_EmptyInputs(t *testing.T) {
	if diff := NewUnifiedDiffer().Diff(nil, nil); diff != nil {
		t.Errorf("expected nil diff for nil inputs, got: %v", diff)
	}

	if diff := NewUnifiedDiffer().Diff([]byte{}, []byte{}); diff != nil {
		t.Errorf("expected nil diff for empty slices, got: %v", diff)
	}

	if got := string(NewUnifiedDiffer().Diff([]byte("some content"), nil)); got != "--- original\n+++ mutated\n@@ -1 +0,0 @@\n-some content\n" {
		t.Errorf("unexpected diff when mutated is empty:\n%s", got)
	}

	if got := string(NewUnifiedDiffer().Diff(nil, []byte("some content"))); got != "--- original\n+++ mutated\n@@ -0,0 +1 @@\n+some content\n" {
		t.Errorf("unexpected diff when original is empty:\n%s", got)
	}
}

func TestUnifiedDiffer_Cases(t *testing.T) {
	makeLines := func(n int) []string {
		lines := make([]string, n)
		for i := range n {
			lines[i] = fmt.Sprintf("L%02d", i+1)
		}

		return lines
	}

	join := func(lines []string) []byte {
		return []byte(strings.Join(lines, "\n") + "\n")
	}

	base := makeLines(12)

	cases := []struct {
		name      string
		orig, mut []byte
		want      string
	}{
		{
			name: "identical",
			orig: join(base),
			mut:  join(base),
			want: "",
		},
		{
			name: "identical missing trailing newline on one side",
			orig: []byte("a\nb"),
			mut:  []byte("a\nb\n"),
			want: "",
		},
		{
			name: "single byte without newline ascending",
			orig: []byte("a"),
			mut:  []byte("b"),
			want: "--- original\n+++ mutated\n@@ -1 +1 @@\n-a\n+b\n",
		},
		{
			name: "single byte without newline descending",
			orig: []byte("b"),
			mut:  []byte("a"),
			want: "--- original\n+++ mutated\n@@ -1 +1 @@\n-b\n+a\n",
		},
		{
			name: "first line changed",
			orig: join(base),
			mut:  bytes.Replace(join(base), []byte("L01\n"), []byte("X01\n"), 1),
			want: "--- original\n+++ mutated\n@@ -1,4 +1,4 @@\n-L01\n+X01\n L02\n L03\n L04\n",
		},
		{
			name: "fourth line changed (skipped == 0)",
			orig: join(base),
			mut:  bytes.Replace(join(base), []byte("L04\n"), []byte("X04\n"), 1),
			want: "--- original\n+++ mutated\n@@ -1,7 +1,7 @@\n L01\n L02\n L03\n-L04\n+X04\n L05\n L06\n L07\n",
		},
		{
			name: "fifth line changed (skipped == 1)",
			orig: join(base),
			mut:  bytes.Replace(join(base), []byte("L05\n"), []byte("X05\n"), 1),
			want: "--- original\n+++ mutated\n@@ -2,7 +2,7 @@\n L02\n L03\n L04\n-L05\n+X05\n L06\n L07\n L08\n",
		},
		{
			name: "middle line changed",
			orig: join(base),
			mut:  bytes.Replace(join(base), []byte("L07\n"), []byte("X07\n"), 1),
			want: "--- original\n+++ mutated\n@@ -4,7 +4,7 @@\n L04\n L05\n L06\n-L07\n+X07\n L08\n L09\n L10\n",
		},
		{
			name: "last line changed",
			orig: join(base),
			mut:  bytes.Replace(join(base), []byte("L12\n"), []byte("X12\n"), 1),
			want: "--- original\n+++ mutated\n@@ -9,4 +9,4 @@\n L09\n L10\n L11\n-L12\n+X12\n",
		},
		{
			name: "insert line in middle",
			orig: join(base),
			mut:  bytes.Replace(join(base), []byte("L07\n"), []byte("NEW\nL07\n"), 1),
			want: "--- original\n+++ mutated\n@@ -4,6 +4,7 @@\n L04\n L05\n L06\n+NEW\n L07\n L08\n L09\n",
		},
		{
			name: "delete line in middle",
			orig: join(base),
			mut:  bytes.Replace(join(base), []byte("L07\n"), nil, 1),
			want: "--- original\n+++ mutated\n@@ -4,7 +4,6 @@\n L04\n L05\n L06\n-L07\n L08\n L09\n L10\n",
		},
		{
			name: "mid-line insertion",
			orig: join(base),
			mut:  bytes.Replace(join(base), []byte("L07\n"), []byte("L07X\n"), 1),
			want: "--- original\n+++ mutated\n@@ -4,7 +4,7 @@\n L04\n L05\n L06\n-L07\n+L07X\n L08\n L09\n L10\n",
		},
		{
			name: "mid-line deletion",
			orig: bytes.Replace(join(base), []byte("L07\n"), []byte("L07X\n"), 1),
			mut:  join(base),
			want: "--- original\n+++ mutated\n@@ -4,7 +4,7 @@\n L04\n L05\n L06\n-L07X\n+L07\n L08\n L09\n L10\n",
		},
		{
			name: "prefix deletion at line start",
			orig: join(base),
			mut:  bytes.Replace(join(base), []byte("L07\n"), []byte("07\n"), 1),
			want: "--- original\n+++ mutated\n@@ -4,7 +4,7 @@\n L04\n L05\n L06\n-L07\n+07\n L08\n L09\n L10\n",
		},
		{
			name: "prefix insertion at line start",
			orig: bytes.Replace(join(base), []byte("L07\n"), []byte("07\n"), 1),
			mut:  join(base),
			want: "--- original\n+++ mutated\n@@ -4,7 +4,7 @@\n L04\n L05\n L06\n-07\n+L07\n L08\n L09\n L10\n",
		},
		{
			name: "suffix mismatch descending with empty context line",
			orig: []byte("L01\nL02\nL03\nL04\nL05\nbb\n\nL08\nL09\nL10\n"),
			mut:  []byte("L01\nL02\nL03\nL04\nL05\naa\n\nL08\nL09\nL10\n"),
			want: "--- original\n+++ mutated\n@@ -3,7 +3,7 @@\n L03\n L04\n L05\n-bb\n+aa\n \n L08\n L09\n",
		},
		{
			name: "suffix mismatch ascending",
			orig: []byte("L01\nL02\nL03\nL04\nL05\naa\n\nL08\nL09\nL10\n"),
			mut:  []byte("L01\nL02\nL03\nL04\nL05\nbb\n\nL08\nL09\nL10\n"),
			want: "--- original\n+++ mutated\n@@ -3,7 +3,7 @@\n L03\n L04\n L05\n-aa\n+bb\n \n L08\n L09\n",
		},
		{
			name: "append line at end",
			orig: join(base),
			mut:  append(join(base), []byte("L13\n")...),
			want: "--- original\n+++ mutated\n@@ -10,3 +10,4 @@\n L10\n L11\n L12\n+L13\n",
		},
		{
			name: "delete line at end",
			orig: join(base),
			mut:  join(base[:11]),
			want: "--- original\n+++ mutated\n@@ -9,4 +9,3 @@\n L09\n L10\n L11\n-L12\n",
		},
		{
			name: "no trailing newline on original",
			orig: []byte("a\nb\nc\nd\ne\nf"),
			mut:  []byte("a\nb\nc\nd\nE\nf\n"),
			want: "--- original\n+++ mutated\n@@ -2,5 +2,5 @@\n b\n c\n d\n-e\n+E\n f\n",
		},
		{
			name: "multi-line change rendered in one hunk",
			orig: join(base),
			mut: func() []byte {
				c := append([]string(nil), base...)
				c[4] = "X05"
				c[6] = "X07"

				return join(c)
			}(),
			want: "--- original\n+++ mutated\n@@ -2,9 +2,9 @@\n L02\n L03\n L04\n-L05\n-L06\n-L07\n+X05\n+L06\n+X07\n L08\n L09\n L10\n",
		},
	}

	differ := NewUnifiedDiffer()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(differ.Diff(tc.orig, tc.mut))
			if got != tc.want {
				t.Fatalf("mismatch:\n--- got ---\n%s--- want ---\n%s", got, tc.want)
			}
		})
	}
}

func TestUnifiedDiffer_DoesNotMutateCallerBuffer(t *testing.T) {
	backing := make([]byte, 4)
	copy(backing, "abcZ")
	orig := backing[:3]

	got := string(NewUnifiedDiffer().Diff(orig, []byte("abd\n")))
	if got != "--- original\n+++ mutated\n@@ -1 +1 @@\n-abc\n+abd\n" {
		t.Fatalf("unexpected diff:\n%s", got)
	}

	if backing[3] != 'Z' {
		t.Fatalf("caller backing array was mutated: got %q", backing)
	}
}
