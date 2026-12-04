package lark

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

func controlTestSnapshot(status string) server.Snapshot {
	now := time.Date(2026, 12, 3, 20, 15, 30, 0, time.UTC)
	duration := 212.0
	snap := server.Snapshot{
		ID:       "r_demo",
		Name:     "周五*音乐房",
		Settings: domain.DefaultSettings("周五*音乐房"),
		Members: []domain.Member{
			{UserID: "u_owner", Name: "房主", Kind: domain.KindHuman, Role: domain.RoleOwner, JoinedAt: now},
			{UserID: "u_bot", Name: "LuckyBot", Kind: domain.KindAgent, Role: domain.RoleMember, JoinedAt: now},
			{UserID: "u_alice", Name: "alice", Kind: domain.KindHuman, Role: domain.RoleMember, JoinedAt: now},
		},
		Playback: domain.PlaybackView{Status: status, EntryID: "e_cur"},
		Votes:    server.VotesView{Count: 1, Threshold: 2, Voters: []string{"u_alice"}},
	}
	if status == domain.StatusPlaying || status == domain.StatusPaused {
		snap.Playback.PositionSec = 45
		snap.Playback.DurationSec = &duration
		snap.Playback.Entry = &domain.Entry{
			ID: "e_cur",
			Track: domain.Track{
				Source:      "youtube",
				SourceID:    "LDU_Txk06tM",
				Title:       "Crab Rave*带特殊字符`_~[]<>\\",
				Artist:      "Noisestorm",
				DurationSec: &duration,
			},
			RequestedBy: "u_bot",
			OnBehalfOf:  "u_alice",
			QueuedAt:    now,
		}
	}
	return snap
}

func controlTestData(status string) ControlCardData {
	return ControlCardData{
		Snapshot: controlTestSnapshot(status),
		Operator: ControlOperator{
			OpenID: "ou_clicker",
			Actor:  domain.Actor{UserID: "u_owner", Name: "房主", Kind: domain.KindHuman, Role: domain.RoleOwner},
		},
		ImgKey: "img_v2_cover",
		Now:    time.Date(2026, 12, 3, 20, 15, 30, 0, time.UTC),
	}
}

func TestBuildControlCardPlaying(t *testing.T) {
	data := controlTestData(domain.StatusPlaying)
	data.Snapshot.Queue = []*domain.Entry{
		{ID: "e1", Track: domain.Track{Title: "晴天", Artist: "周杰伦"}, RequestedBy: "u_alice"},
		{ID: "e2", Track: domain.Track{Title: "Lemon", Artist: "米津玄师"}, RequestedBy: "u_owner"},
		{ID: "e3", Track: domain.Track{Title: "夜曲", Artist: "周杰伦"}, RequestedBy: "u_bot"},
		{ID: "e4", Track: domain.Track{Title: "-fourth-", Artist: "someone"}, RequestedBy: "u_alice"},
	}
	card := BuildControlCard(data)
	controlRequireValidCardV2(t, card)

	if card["schema"] != "2.0" {
		t.Fatalf("schema = %v", card["schema"])
	}
	if card["config"].(map[string]any)["update_multi"] != true {
		t.Fatal("update_multi must be true")
	}
	header := card["header"].(map[string]any)
	if header["template"] != "blue" {
		t.Fatalf("playing template = %v", header["template"])
	}
	if got := header["title"].(map[string]any)["content"]; got != "正在播放 · 周五*音乐房" {
		t.Fatalf("plain_text header must not markdown-escape room name: %v", got)
	}

	elements := controlBodyElements(t, card)
	if len(elements) != 9 {
		t.Fatalf("playing without search should have 9 body elements, got %d", len(elements))
	}
	main := elements[0].(map[string]any)
	columns := main["columns"].([]any)
	if len(columns) != 2 {
		t.Fatalf("cover should add a column, got %d", len(columns))
	}
	img := columns[0].(map[string]any)["elements"].([]any)[0].(map[string]any)
	if img["scale_type"] != "crop_center" || img["size"] != "medium" || img["preview"] != false {
		t.Fatalf("unexpected img fields: %v", img)
	}
	if _, ok := img["mode"]; ok {
		t.Fatal("img.mode is a legacy field and must not be emitted")
	}
	mainText := columns[1].(map[string]any)["elements"].([]any)[0].(map[string]any)["content"].(string)
	for _, want := range []string{
		`Crab Rave\*带特殊字符`,
		"作者：Noisestorm",
		"点歌：LuckyBot [AI]（代 alice 点）",
		"状态：播放中 · 00:45 / 03:32",
		"切歌投票：1 / 2",
	} {
		if !strings.Contains(mainText, want) {
			t.Fatalf("main area missing %q: %s", want, mainText)
		}
	}

	queueText := elements[2].(map[string]any)["content"].(string)
	for _, want := range []string{"1. 晴天 — 周杰伦（alice）", "2. Lemon — 米津玄师（房主）", "3. 夜曲 — 周杰伦（LuckyBot [AI]）", "其余 1 首，@我发送“队列”查看"} {
		if !strings.Contains(queueText, want) {
			t.Fatalf("queue preview missing %q: %s", want, queueText)
		}
	}

	form := elements[4].(map[string]any)
	if form["tag"] != "form" || form["name"] != "play_form" {
		t.Fatalf("form must be a root body element: %v", form)
	}
	input := controlFindElement(t, elements, "inp_play_query")
	if input["name"] != "query" || input["input_type"] != "text" || input["width"] != "fill" || input["max_length"] != 200 || input["required"] != false {
		t.Fatalf("unexpected input: %v", input)
	}
	placeholder := input["placeholder"].(map[string]any)
	if placeholder["tag"] != "plain_text" || placeholder["content"] != "输入歌名关键词或歌曲链接" {
		t.Fatalf("unexpected placeholder: %v", placeholder)
	}
	submit := controlFindElement(t, elements, "btn_form_play")
	if submit["name"] != "btn_form_play" || submit["form_action_type"] != "submit" {
		t.Fatalf("unexpected form submit button: %v", submit)
	}

	upper := controlFindRow(t, elements, "btn_skip")
	if upper["flex_mode"] != "trisect" || len(upper["columns"].([]any)) != 3 {
		t.Fatalf("unexpected upper button row: %v", upper)
	}
	lower := controlFindRow(t, elements, "btn_retract_mine")
	if lower["flex_mode"] != "trisect" || len(lower["columns"].([]any)) != 3 {
		t.Fatalf("unexpected lower button row: %v", lower)
	}
	footer := elements[8].(map[string]any)
	if footer["text_size"] != "notation" || !strings.Contains(footer["content"].(string), "更新于 20:15:30 · 所有人共用此卡，操作按本人权限校验") {
		t.Fatalf("unexpected footer: %v", footer)
	}

	encoded, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{`"mode"`, `"open_url"`, `mgt_`, `#token=`} {
		if bytes.Contains(encoded, []byte(forbidden)) {
			t.Fatalf("card contains forbidden %s: %s", forbidden, encoded)
		}
	}
}

func TestBuildControlCardPausedAndIdle(t *testing.T) {
	paused := BuildControlCard(controlTestData(domain.StatusPaused))
	controlRequireValidCardV2(t, paused)
	header := paused["header"].(map[string]any)
	if header["template"] != "grey" || header["title"].(map[string]any)["content"] != "已暂停 · 周五*音乐房" {
		t.Fatalf("unexpected paused header: %v", header)
	}
	pausedElements := controlBodyElements(t, paused)
	toggle := controlFindElement(t, pausedElements, "btn_toggle_pause")
	if got := controlButtonValue(t, toggle); !reflect.DeepEqual(got, map[string]any{
		"action": ControlActionResume, "room_id": "r_demo", "entry_id": "e_cur",
	}) {
		t.Fatalf("paused toggle value = %v", got)
	}
	if text := controlFindElement(t, pausedElements, "btn_toggle_pause")["text"].(map[string]any)["content"]; text != "继续" {
		t.Fatalf("paused toggle text = %v", text)
	}

	idleData := controlTestData(domain.StatusIdle)
	idleData.ImgKey = ""
	idle := BuildControlCard(idleData)
	controlRequireValidCardV2(t, idle)
	idleHeader := idle["header"].(map[string]any)
	if idleHeader["template"] != "grey" || idleHeader["title"].(map[string]any)["content"] != "等待点歌 · 周五*音乐房" {
		t.Fatalf("unexpected idle header: %v", idleHeader)
	}
	idleElements := controlBodyElements(t, idle)
	if len(idleElements) != 6 {
		t.Fatalf("idle without queue should have 6 body elements, got %d", len(idleElements))
	}
	if !strings.Contains(idleElements[0].(map[string]any)["content"].(string), "当前没有正在播放的歌曲") {
		t.Fatalf("idle hint = %v", idleElements[0])
	}
	if idleElements[2].(map[string]any)["tag"] != "form" {
		t.Fatalf("idle must still have root form: %v", idleElements[2])
	}
	lower := controlFindRow(t, idleElements, "btn_refresh")
	if lower["flex_mode"] != "bisect" || len(lower["columns"].([]any)) != 2 {
		t.Fatalf("idle lower row should be bisect with two buttons: %v", lower)
	}
	for _, absent := range []string{"btn_skip", "btn_vote_skip", "btn_toggle_pause", "btn_retract_mine"} {
		if controlFindElementRecursive(idleElements, absent) != nil {
			t.Fatalf("idle card must not contain %s", absent)
		}
	}
}

func TestBuildControlCardIdleWithQueueAndNoCover(t *testing.T) {
	data := controlTestData(domain.StatusIdle)
	data.ImgKey = ""
	data.Snapshot.Queue = []*domain.Entry{
		nil,
		{ID: "e1", Track: domain.Track{Title: "待播曲", Artist: "歌手"}, RequestedBy: "u_alice"},
	}
	card := BuildControlCard(data)
	controlRequireValidCardV2(t, card)
	elements := controlBodyElements(t, card)
	if len(elements) != 8 {
		t.Fatalf("idle with queue should have 8 body elements, got %d", len(elements))
	}
	queueText := elements[2].(map[string]any)["content"].(string)
	if !strings.Contains(queueText, "1. 待播曲 — 歌手（alice）") || strings.Contains(queueText, "其余") {
		t.Fatalf("nil queue entries should be ignored: %s", queueText)
	}

	playingData := controlTestData(domain.StatusPlaying)
	playingData.ImgKey = ""
	playing := BuildControlCard(playingData)
	controlRequireValidCardV2(t, playing)
	main := controlBodyElements(t, playing)[0].(map[string]any)
	if len(main["columns"].([]any)) != 1 {
		t.Fatalf("no cover should produce one main column: %v", main)
	}
}

func TestBuildControlCardEmbeddedSearch(t *testing.T) {
	data := controlTestData(domain.StatusPlaying)
	durations := []float64{269, 310, 225, 180, 200, 999, 1000}
	tracks := make([]ControlTrackRef, 0, len(durations))
	for i, duration := range durations {
		d := duration
		tracks = append(tracks, ControlTrackRef{
			Source: "youtube", SourceID: fmt.Sprintf("vid_%d", i+1),
			Title: fmt.Sprintf("晴天 %d", i+1), Artist: "周杰伦", Duration: &d,
		})
	}
	data.Search = &ControlSearchState{ID: "cs_01", Query: "晴天*", Tracks: tracks}
	card := BuildControlCard(data)
	controlRequireValidCardV2(t, card)
	elements := controlBodyElements(t, card)

	heading := ""
	for _, raw := range elements {
		if m, ok := raw.(map[string]any); ok && m["tag"] == "markdown" && strings.Contains(m["content"].(string), "搜索结果") {
			heading = m["content"].(string)
			break
		}
	}
	if !strings.Contains(heading, `晴天\*`) {
		t.Fatalf("search query should be markdown-escaped: %s", heading)
	}

	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("btn_search_pick_%d", i)
		button := controlFindElement(t, elements, id)
		if button == nil {
			t.Fatalf("missing %s", id)
		}
		want := map[string]any{
			"action": ControlActionEnqueueTrack, "room_id": "r_demo",
			"source": "youtube", "source_id": fmt.Sprintf("vid_%d", i), "search_id": "cs_01",
		}
		if got := controlButtonValue(t, button); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s value = %v, want %v", id, got, want)
		}
		row := controlFindRow(t, elements, id)
		columns := row["columns"].([]any)
		if len(columns) != 2 || columns[0].(map[string]any)["weight"] != 4 || columns[1].(map[string]any)["weight"] != 1 {
			t.Fatalf("unexpected search row for %s: %v", id, row)
		}
	}
	if controlFindElementRecursive(elements, "btn_search_pick_6") != nil {
		t.Fatal("search results must be capped at five")
	}
	closeButton := controlFindElement(t, elements, "btn_search_close")
	if got := controlButtonValue(t, closeButton); !reflect.DeepEqual(got, map[string]any{
		"action": ControlActionCloseSearch, "room_id": "r_demo", "search_id": "cs_01",
	}) {
		t.Fatalf("close_search value = %v", got)
	}

	data.Search = &ControlSearchState{Query: "missing id", Tracks: tracks[:1]}
	withoutID := BuildControlCard(data)
	if controlFindElementRecursive(controlBodyElements(t, withoutID), "btn_search_pick_1") != nil {
		t.Fatal("search state without an id must not produce callbacks with an empty search_id")
	}
}

func TestBuildControlCardCallbackValues(t *testing.T) {
	card := BuildControlCard(controlTestData(domain.StatusPlaying))
	controlRequireValidCardV2(t, card)
	elements := controlBodyElements(t, card)
	want := map[string]map[string]any{
		"btn_form_play": {
			"action": ControlActionPlayForm, "room_id": "r_demo",
		},
		"btn_skip": {
			"action": ControlActionSkip, "room_id": "r_demo", "entry_id": "e_cur",
		},
		"btn_vote_skip": {
			"action": ControlActionVoteSkip, "room_id": "r_demo", "entry_id": "e_cur",
		},
		"btn_toggle_pause": {
			"action": ControlActionPause, "room_id": "r_demo", "entry_id": "e_cur",
		},
		"btn_retract_mine": {
			"action": ControlActionRetractMine, "room_id": "r_demo",
		},
		"btn_refresh": {
			"action": ControlActionRefresh, "room_id": "r_demo",
		},
		"btn_open_screen": {
			"action": ControlActionOpenScreen, "room_id": "r_demo",
		},
	}
	for id, expected := range want {
		button := controlFindElement(t, elements, id)
		if button == nil {
			t.Fatalf("missing callback button %s", id)
		}
		if got := controlButtonValue(t, button); !reflect.DeepEqual(got, expected) {
			t.Fatalf("%s value = %v, want %v", id, got, expected)
		}
		behaviors := button["behaviors"].([]any)
		if len(behaviors) != 1 || behaviors[0].(map[string]any)["type"] != "callback" {
			t.Fatalf("%s must use exactly one callback behavior: %v", id, behaviors)
		}
	}
}

func TestBuildControlCardOperatorDoesNotChangeSharedView(t *testing.T) {
	data := controlTestData(domain.StatusPlaying)
	first := BuildControlCard(data)
	data.Operator = ControlOperator{
		OpenID: "ou_other",
		Actor:  domain.Actor{UserID: "u_alice", Name: "alice", Kind: domain.KindHuman, Role: domain.RoleMember},
	}
	second := BuildControlCard(data)
	if !reflect.DeepEqual(first, second) {
		t.Fatal("operator must not change a shared control card; authorization belongs to the server")
	}
}

func TestBuildControlCardIsPureAndDeterministic(t *testing.T) {
	data := controlTestData(domain.StatusPlaying)
	data.Snapshot.Queue = []*domain.Entry{
		{ID: "e1", Track: domain.Track{Title: "q1"}, RequestedBy: "u_alice"},
	}
	data.Search = &ControlSearchState{ID: "cs_pure", Query: "q", Tracks: []ControlTrackRef{
		{Source: "fake", SourceID: "t1", Title: "q1", Artist: "a"},
	}}
	beforeSnapshot, _ := json.Marshal(data.Snapshot)
	beforeSearch, _ := json.Marshal(data.Search)

	first := BuildControlCard(data)
	second := BuildControlCard(data)
	if !reflect.DeepEqual(first, second) {
		t.Fatal("same input must produce the same card")
	}
	afterSnapshot, _ := json.Marshal(data.Snapshot)
	afterSearch, _ := json.Marshal(data.Search)
	if !bytes.Equal(beforeSnapshot, afterSnapshot) || !bytes.Equal(beforeSearch, afterSearch) {
		t.Fatal("BuildControlCard must not mutate its input")
	}
}

func TestBuildControlCardFallbacks(t *testing.T) {
	t.Run("playing without entry becomes idle", func(t *testing.T) {
		data := controlTestData(domain.StatusPlaying)
		data.Snapshot.Playback.Entry = nil
		card := BuildControlCard(data)
		controlRequireValidCardV2(t, card)
		if got := card["header"].(map[string]any)["title"].(map[string]any)["content"]; got != "等待点歌 · 周五*音乐房" {
			t.Fatalf("inconsistent playback should fall back to idle: %v", got)
		}
		if controlFindElementRecursive(controlBodyElements(t, card), "btn_skip") != nil {
			t.Fatal("idle fallback must not expose current-entry controls")
		}
	})

	t.Run("entry id falls back to playback view", func(t *testing.T) {
		data := controlTestData(domain.StatusPlaying)
		data.Snapshot.Playback.Entry.ID = ""
		data.Snapshot.Playback.EntryID = "e_fallback"
		card := BuildControlCard(data)
		button := controlFindElement(t, controlBodyElements(t, card), "btn_skip")
		if got := controlButtonValue(t, button)["entry_id"]; got != "e_fallback" {
			t.Fatalf("entry_id = %v, want e_fallback", got)
		}
	})

	t.Run("unknown artist duration and member", func(t *testing.T) {
		data := controlTestData(domain.StatusPlaying)
		data.ImgKey = ""
		data.Snapshot.Playback.DurationSec = nil
		data.Snapshot.Playback.Entry.Track.Artist = "  "
		data.Snapshot.Playback.Entry.RequestedBy = "u_missing"
		card := BuildControlCard(data)
		main := controlBodyElements(t, card)[0].(map[string]any)
		text := main["columns"].([]any)[0].(map[string]any)["elements"].([]any)[0].(map[string]any)["content"].(string)
		for _, want := range []string{"作者：未知艺术家", "状态：播放中 · 时长未知", `点歌：u\_missing`} {
			if !strings.Contains(text, want) {
				t.Fatalf("fallback text missing %q: %s", want, text)
			}
		}
	})
}

func controlBodyElements(t *testing.T, card map[string]any) []any {
	t.Helper()
	body, ok := card["body"].(map[string]any)
	if !ok {
		t.Fatalf("card body is not an object: %v", card)
	}
	elements, ok := body["elements"].([]any)
	if !ok {
		t.Fatalf("card body elements are not an array: %v", body)
	}
	return elements
}

func controlFindElement(t *testing.T, elements []any, id string) map[string]any {
	t.Helper()
	if found := controlFindElementRecursive(elements, id); found != nil {
		return found
	}
	t.Fatalf("element %s not found", id)
	return nil
}

func controlFindElementRecursive(elements []any, id string) map[string]any {
	for _, raw := range elements {
		node, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if node["element_id"] == id {
			return node
		}
		for _, key := range []string{"elements", "columns"} {
			if children, ok := node[key].([]any); ok {
				if found := controlFindElementRecursive(children, id); found != nil {
					return found
				}
			}
		}
	}
	return nil
}

func controlFindRow(t *testing.T, elements []any, buttonID string) map[string]any {
	t.Helper()
	for _, raw := range elements {
		node, ok := raw.(map[string]any)
		if !ok || node["tag"] != "column_set" {
			continue
		}
		columns, _ := node["columns"].([]any)
		for _, rawColumn := range columns {
			column, _ := rawColumn.(map[string]any)
			children, _ := column["elements"].([]any)
			if controlFindElementRecursive(children, buttonID) != nil {
				return node
			}
		}
	}
	t.Fatalf("row containing %s not found", buttonID)
	return nil
}

func controlButtonValue(t *testing.T, button map[string]any) map[string]any {
	t.Helper()
	behaviors, ok := button["behaviors"].([]any)
	if !ok || len(behaviors) != 1 {
		t.Fatalf("button behaviors = %v", button["behaviors"])
	}
	behavior := behaviors[0].(map[string]any)
	if behavior["type"] != "callback" {
		t.Fatalf("behavior type = %v", behavior["type"])
	}
	value, ok := behavior["value"].(map[string]any)
	if !ok {
		t.Fatalf("callback value is not an object: %v", behavior["value"])
	}
	return value
}

// controlV2Allowed is a strict test-side allowlist for the components emitted by
// BuildControlCard, based on the official Feishu Card JSON 2.0 documentation.
var controlV2Allowed = map[string]map[string]bool{
	"root":       {"schema": true, "config": true, "header": true, "body": true},
	"config":     {"update_multi": true},
	"header":     {"title": true, "template": true},
	"title":      {"tag": true, "content": true},
	"body":       {"elements": true},
	"hr":         {"tag": true},
	"markdown":   {"tag": true, "content": true, "text_size": true},
	"img":        {"tag": true, "img_key": true, "alt": true, "preview": true, "scale_type": true, "size": true},
	"column_set": {"tag": true, "flex_mode": true, "horizontal_spacing": true, "columns": true},
	"column":     {"tag": true, "width": true, "weight": true, "vertical_align": true, "elements": true},
	"form":       {"tag": true, "element_id": true, "name": true, "elements": true},
	"input":      {"tag": true, "element_id": true, "name": true, "input_type": true, "width": true, "max_length": true, "required": true, "placeholder": true},
	"button":     {"tag": true, "element_id": true, "name": true, "text": true, "type": true, "width": true, "behaviors": true, "form_action_type": true},
	"behaviors":  {"type": true, "value": true},
	"plain_text": {"tag": true, "content": true},
}

func controlRequireValidCardV2(t *testing.T, card map[string]any) {
	t.Helper()
	if err := controlValidateCardV2(card); err != nil {
		t.Fatalf("invalid Card JSON 2.0: %v", err)
	}
}

func controlValidateCardV2(card map[string]any) error {
	return controlValidateV2Node("root", card, "card")
}

func controlValidateV2Node(kind string, node map[string]any, path string) error {
	allowed, ok := controlV2Allowed[kind]
	if !ok {
		return fmt.Errorf("unknown component %q at %s", kind, path)
	}
	for key, value := range node {
		if !allowed[key] {
			return fmt.Errorf("field %s.%s is not allowed for %s", path, key, kind)
		}
		switch key {
		case "header", "config", "body", "title", "text", "alt", "placeholder":
			child, ok := value.(map[string]any)
			if !ok {
				return fmt.Errorf("%s.%s must be an object", path, key)
			}
			childKind := key
			if key == "text" || key == "alt" || key == "placeholder" {
				childKind = "plain_text"
			}
			if err := controlValidateV2Node(childKind, child, path+"."+key); err != nil {
				return err
			}
		case "elements", "columns":
			children, ok := value.([]any)
			if !ok {
				return fmt.Errorf("%s.%s must be an array", path, key)
			}
			for i, raw := range children {
				child, ok := raw.(map[string]any)
				if !ok {
					return fmt.Errorf("%s.%s[%d] must be an object", path, key, i)
				}
				tag, _ := child["tag"].(string)
				if err := controlValidateV2Node(tag, child, fmt.Sprintf("%s.%s[%d]", path, key, i)); err != nil {
					return err
				}
			}
		case "behaviors":
			behaviors, ok := value.([]any)
			if !ok {
				return fmt.Errorf("%s.behaviors must be an array", path)
			}
			for i, raw := range behaviors {
				behavior, ok := raw.(map[string]any)
				if !ok {
					return fmt.Errorf("%s.behaviors[%d] must be an object", path, i)
				}
				if err := controlValidateV2Node("behaviors", behavior, fmt.Sprintf("%s.behaviors[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
