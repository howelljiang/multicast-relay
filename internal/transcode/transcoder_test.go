package transcode

import "testing"

func TestSplitShellArgs(t *testing.T) {
	in := `-hwaccel vaapi -vf "scale_vaapi=w='min(1920,iw)':h=-2:format=nv12" -c:v h264_vaapi -rc_mode CQP -qp 23`
	got := splitShellArgs(in)
	want := []string{
		"-hwaccel", "vaapi",
		"-vf", "scale_vaapi=w='min(1920,iw)':h=-2:format=nv12",
		"-c:v", "h264_vaapi",
		"-rc_mode", "CQP",
		"-qp", "23",
	}
	if len(got) != len(want) {
		t.Fatalf("len=%d want %d: %#v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("arg[%d]=%q want %q", i, got[i], want[i])
		}
	}
}
