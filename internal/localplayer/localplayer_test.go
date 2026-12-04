package localplayer

import "testing"

func TestParseWindowTitle(t *testing.T) {
	tests := []struct {
		exe, title, wantPlayer, wantArtist, wantTitle string
		wantPlaying, wantOK                           bool
	}{
		{"vlc.exe", "Artist - Song.mp3 - VLC media player", "VLC", "Artist", "Song", true, true},
		{`C:\Program Files\VideoLAN\VLC\vlc.exe`, "Movie.mkv - VLC media player", "VLC", "", "Movie", true, true},
		{"vlc.exe", "VLC media player", "", "", "", false, false},
		{"wmplayer.exe", "Track Name - Windows Media Player", "Windows Media Player", "", "Track Name", true, true},
		{"wmplayer.exe", "Windows Media Player", "", "", "", false, false},
		{"mpc-hc64.exe", "Episode 01.mkv - Media Player Classic Home Cinema", "MPC-HC", "", "Episode 01", true, true},
		{"mpv.exe", "Artist - Live.flac - mpv", "MPV", "Artist", "Live", true, true},
		{"potplayermini64.exe", "Concert.mp4 - PotPlayer", "PotPlayer", "", "Concert", true, true},
		{"winamp.exe", "12. Artist - Title - Winamp [Paused]", "Winamp", "Artist", "Title", false, true},
		{"winamp.exe", "1. Artist - Title - Winamp [Stopped]", "", "", "", false, false},
		{"foobar2000.exe", "Artist - Album Track [foobar2000 v2.1]", "foobar2000", "Artist", "Album Track", true, true},
		{"aimp.exe", "Band - Song.opus - AIMP", "AIMP", "Band", "Song", true, true},
		{"notvlc.exe", "Artist - Song - VLC media player", "", "", "", false, false},
	}
	for _, tc := range tests {
		p, a, tr, pl, ok := ParseWindowTitle(tc.exe, tc.title)
		if ok != tc.wantOK || p != tc.wantPlayer || a != tc.wantArtist || tr != tc.wantTitle || pl != tc.wantPlaying {
			t.Errorf("ParseWindowTitle(%q,%q) = (%q,%q,%q,%v,%v), want (%q,%q,%q,%v,%v)",
				tc.exe, tc.title, p, a, tr, pl, ok, tc.wantPlayer, tc.wantArtist, tc.wantTitle, tc.wantPlaying, tc.wantOK)
		}
	}
	if !IsKnownPlayerExe(`C:\Apps\vlc.exe`) || IsKnownPlayerExe(`C:\Apps\notvlc.exe`) {
		t.Fatal("IsKnownPlayerExe mismatch")
	}
}
