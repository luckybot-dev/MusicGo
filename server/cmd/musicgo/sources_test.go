package main

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/luckybot-dev/MusicGo/server/internal/mygo/plugin"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	fakesrc "github.com/luckybot-dev/MusicGo/server/internal/source/fake"
	"github.com/luckybot-dev/MusicGo/server/internal/source/mygosrc"
	youtubesrc "github.com/luckybot-dev/MusicGo/server/internal/source/youtube"
)

func TestBuildSources(t *testing.T) {
	p, err := plugin.Load(filepath.Join("..", "..", "internal", "mygo", "examples", "demo-plugin"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	demo, err := mygosrc.New(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	builtin := []source.Source{fakesrc.New(), youtubesrc.New("", "", nil, nil)}
	for list, want := range map[string][]string{
		"":                {"fake", "youtube", "demo"},
		" demo , youtube": {"demo", "youtube"},
		"youtube,":        {"youtube"},
	} {
		reg, err := buildSources(list, builtin, []*mygosrc.Source{demo})
		if err != nil || !reflect.DeepEqual(reg.Names(), want) {
			t.Fatalf("%q: got %v %v, want %v", list, reg, err, want)
		}
		_, hasAudio := reg.Audio("demo")
		if on := want[0] == "demo" || len(want) == 3; hasAudio != on {
			t.Errorf("%q: demo audio registered = %v", list, hasAudio)
		}
	}
	for _, list := range []string{"nope", ",", "youtube,spotify"} {
		if _, err := buildSources(list, builtin, nil); err == nil {
			t.Errorf("%q should fail", list)
		}
	}
	reg, _ := buildSources("demo", builtin, []*mygosrc.Source{demo})
	if _, ok := reg.ForURL("https://www.youtube.com/watch?v=dQw4w9WgXcQ"); ok {
		t.Error("a source that is off must not match links")
	}
	if _, err := buildSources("", builtin, []*mygosrc.Source{demo, demo}); err == nil {
		t.Error("two plugins of one name should fail")
	}
}

// 名字冲突的插件只是不加载，服务照常启动；插件目录总是绝对路径。
func TestLoadSourcesSkipsClashingPlugins(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	for folder, id := range map[string]string{"one": "youtube", "two": "mine"} {
		dir := filepath.Join(root, "plugins", folder)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		manifest := `{"id":"` + id + `","name":"X","version":"1.0.0","main":"index.js","playback":"stream"}`
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte("export function search() { return {} }\nexport function stream() { return {} }"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MUSICGO_PLUGIN_DIR", "")
	t.Setenv("MUSICGO_SOURCES", "")
	var log bytes.Buffer
	reg, done, err := loadSources("musicgo.db", "", nil, slog.New(slog.NewTextHandler(&log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if got := reg.Names(); !reflect.DeepEqual(got, []string{"fake", "youtube", "mine"}) {
		t.Errorf("sources: %v\n%s", got, log.String())
	}
	if dir, data := pluginDirs("musicgo.db"); !filepath.IsAbs(dir) || !filepath.IsAbs(data) {
		t.Errorf("relative plugin folders: %s, %s", dir, data)
	}
}
