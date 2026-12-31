package config

import "testing"

func TestGlobPatternMatches(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		path    string
		want    bool
	}{
		{"eaDir top-level file", "@eaDir/**", "/photos/@eaDir/a.jpg", true},
		{"eaDir nested file", "@eaDir/**", "/photos/@eaDir/sub/a.jpg", true},
		{"eaDir nested dir", "@eaDir/**", "/photos/x/@eaDir/a.jpg", false},
		{"eaDir prefix mismatch", "@eaDir/**", "/photos/@eaDirx/a.jpg", false},
		{"thumbnails root", "**/thumbnails/**", "/photos/thumbnails/a.jpg", true},
		{"thumbnails nested", "**/thumbnails/**", "/photos/a/b/thumbnails/c.jpg", true},
		{"thumbnails filename", "**/thumbnails/**", "/photos/a/thumbnails.jpg", false},
		{"dotfile root", "._*", "/photos/._IMG.jpg", true},
		{"dotfile nested", "._*", "/photos/sub/._IMG.jpg", false},
		{"dotfile anywhere", "**/._*", "/photos/sub/._IMG.jpg", true},
		{"year root", "2025/**/*.jpg", "/photos/2025/a.jpg", true},
		{"year nested", "2025/**/*.jpg", "/photos/2025/06/a.jpg", true},
		{"year mismatch", "2025/**/*.jpg", "/photos/2024/a.jpg", false},
		{"year ext mismatch", "2025/**/*.jpg", "/photos/2025/a.png", false},
		{"leading slash normalized", "/@eaDir/**", "/photos/@eaDir/a.jpg", true},
		{"leading dot slash normalized", "./2025/*.jpg", "/photos/2025/a.jpg", true},
		{"star single segment", "*.jpg", "/photos/a.jpg", true},
		{"star no cross slash", "*.jpg", "/photos/sub/a.jpg", false},
		{"question mark", "IMG_?.jpg", "/photos/IMG_1.jpg", true},
		{"question mark too long", "IMG_?.jpg", "/photos/IMG_10.jpg", false},
		{"char class match", "IMG_[0-9].jpg", "/photos/IMG_3.jpg", true},
		{"char class mismatch", "IMG_[0-9].jpg", "/photos/IMG_x.jpg", false},
		{"negated class rejects", "[^a]*.jpg", "/photos/a.jpg", false},
		{"negated class accepts", "[^a]*.jpg", "/photos/b.jpg", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{
				SFTP: SFTPConfig{RemotePath: "/photos"},
				Sync: SyncConfig{Include: []string{tc.pattern}},
			}
			if got := c.MatchesPath(tc.path); got != tc.want {
				t.Fatalf("MatchesPath(%q) with pattern %q = %v, want %v", tc.path, tc.pattern, got, tc.want)
			}
		})
	}
}

func TestCompileGlobRejectsInvalid(t *testing.T) {
	cases := []struct {
		pattern string
		wantErr bool
	}{
		{"[unclosed", true},
		{"@eaDir/[", true},
		{"", true},
		{"@eaDir/**", false},
	}
	for _, tc := range cases {
		t.Run(tc.pattern, func(t *testing.T) {
			_, err := compileGlob(tc.pattern)
			if (err != nil) != tc.wantErr {
				t.Fatalf("compileGlob(%q) error = %v, wantErr %v", tc.pattern, err, tc.wantErr)
			}
		})
	}
}

func TestMatchesPathPrecedence(t *testing.T) {
	cases := []struct {
		name       string
		include    []string
		exclude    []string
		extensions []string
		path       string
		want       bool
	}{
		{"all empty", nil, nil, nil, "/photos/a.raw", true},
		{"exclude beats include", []string{"**"}, []string{"@eaDir/**"}, []string{".jpg"}, "/photos/@eaDir/a.jpg", false},
		{"exclude beats extensions", nil, []string{"2025/**"}, []string{".jpg"}, "/photos/2025/a.jpg", false},
		{"include restricts miss", []string{"2025/**"}, nil, nil, "/photos/2024/a.jpg", false},
		{"include restricts hit", []string{"2025/**"}, nil, nil, "/photos/2025/a.jpg", true},
		{"include matches ext mismatches", []string{"2025/**"}, nil, []string{".jpg"}, "/photos/2025/a.png", false},
		{"extension case-insensitive", []string{"2025/**"}, nil, []string{".jpg"}, "/photos/2025/a.JPG", true},
		{"exclude only pass", nil, []string{"._*"}, nil, "/photos/a.jpg", true},
		{"exclude only blocked", nil, []string{"._*"}, nil, "/photos/._a.jpg", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{
				SFTP: SFTPConfig{RemotePath: "/photos"},
				Sync: SyncConfig{
					Include:    tc.include,
					Exclude:    tc.exclude,
					Extensions: tc.extensions,
				},
			}
			if got := c.MatchesPath(tc.path); got != tc.want {
				t.Fatalf("MatchesPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}
