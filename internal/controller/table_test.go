package controller

import "testing"

func TestRenderTable(t *testing.T) {
	cases := map[string]struct {
		header, footer []string
		rows           [][]string
		align, want    string
	}{
		"header only": {
			header: []string{"PACKAGE", "SCORE"},
			align:  "<>",
			want:   " PACKAGE │ SCORE \n",
		},
		"single-column footer without rows": {
			header: []string{"PATH"},
			footer: []string{"TOTAL"},
			align:  "<",
			want:   " PATH  \n───────\n TOTAL \n",
		},
		"alignments, UTF-8, short row, and footer": {
			header: []string{"NAME", "MID", "NUM", "NOTE", "EXTRA"},
			rows:   [][]string{{"café.go", "12", "7", "ok", "x"}, {"b.go", "1"}},
			footer: []string{"TOTAL", "12345", "100%", "", "y"},
			align:  "<^>",
			want: "" +
				" NAME    │  MID  │  NUM │ NOTE │ EXTRA \n" +
				"─────────┼───────┼──────┼──────┼───────\n" +
				" café.go │  12   │    7 │ ok   │ x     \n" +
				" b.go    │   1   │      │      │       \n" +
				"─────────┼───────┼──────┼──────┼───────\n" +
				" TOTAL   │ 12345 │ 100% │      │ y     \n",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := renderTable(tc.header, tc.rows, tc.footer, tc.align); got != tc.want {
				t.Fatalf("renderTable() =\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}
