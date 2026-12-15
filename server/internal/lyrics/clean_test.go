package lyrics

import "testing"

func TestBuildCleanQuery(t *testing.T) {
	cases := []struct {
		name   string
		title  string
		artist string
		want   string
	}{
		{
			name:   "youtube mv and topic suffix",
			title:  "晴天 (Official Music Video) 【高音质】",
			artist: "Jay Chou - Topic",
			want:   "Jay Chou 晴天",
		},
		{
			name:   "vevo suffix",
			title:  "Blank Space (Official Video)",
			artist: "TaylorSwiftVEVO",
			want:   "TaylorSwift Blank Space",
		},
		{
			name:   "official channel suffix",
			title:  "夜に駆ける [Official MV]",
			artist: "YOASOBI Official",
			want:   "YOASOBI 夜に駆ける",
		},
		{
			name:   "already has artist dash title",
			title:  "周杰伦 - 晴天 (Live)",
			artist: "某搬运号",
			want:   "周杰伦 - 晴天",
		},
		{
			name:   "title already contains artist case-insensitive",
			title:  "yoasobi idol [4K]",
			artist: "YOASOBI",
			want:   "yoasobi idol",
		},
		{
			name:   "bilibili brackets",
			title:  "【4K修复】Lemon（完整版）",
			artist: "米津玄師",
			want:   "米津玄師 Lemon",
		},
		{
			name:   "empty artist",
			title:  "Spring Day (Official MV)",
			artist: "   ",
			want:   "Spring Day",
		},
		{
			name:   "suffix-only artist stays intact",
			title:  "Test Song",
			artist: "Official",
			want:   "Official Test Song",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildCleanQuery(tc.title, tc.artist)
			if got != tc.want {
				t.Fatalf("BuildCleanQuery(%q, %q) = %q, want %q", tc.title, tc.artist, got, tc.want)
			}
		})
	}
}
