package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

// 批量编辑队列：一次提交多条增删改，全部成功才生效，任何一条失败整批不生效。
// 每条操作仍按单条接口的规则执行（查重、上限、fair 落点、只能撤回自己的歌……），
// 所以批量不会绕开任何限制，也不会动别人点的歌。

const (
	OpAdd     = "add"
	OpRemove  = "remove"
	OpReorder = "reorder"
	OpMove    = "move"

	// MaxBatchOps 是普通成员一批最多的操作数；DJ 期间放宽到 MaxBatchOpsDJ。
	MaxBatchOps   = 20
	MaxBatchOpsDJ = 50

	CodeStaleQueue = "stale_queue"
)

// BatchOp 是一条批量操作。add 的曲目由接口层先解析好放进 Track。
type BatchOp struct {
	Op         string
	Track      *Track
	OnBehalfOf string
	// Set 只用于 add：DJ 段落。写已有的 set_id（s_ 开头）表示加到该段落末尾；
	// 写其他任意标签表示本批新建的段落，同一标签的歌连成一段。
	Set      string
	EntryID  string   // remove / move
	EntryIDs []string // reorder
	Position int      // move
}

// BatchResult 是一条操作的结果。Err 非空表示这条失败。
type BatchResult struct {
	Index int
	Op    string
	Entry *Entry
	Err   *Error
}

// BatchOutcome 是整批的结果。Applied 为 false 时房间状态与调用前完全一样。
type BatchOutcome struct {
	Applied      bool
	Results      []BatchResult
	Queue        []*Entry // 执行后（dry_run 时为预演后）的待播队列
	Current      *Entry
	QueueVersion string
}

// QueueVersion 是待播队列（含正在播放）的指纹，用于 if_queue_version：
// 只随队列内容和顺序变化，不受在线人数等无关事件影响。
func (r *Room) QueueVersion() string {
	h := sha256.New()
	if r.Current != nil {
		h.Write([]byte(r.Current.ID))
	}
	for _, e := range r.Queue {
		h.Write([]byte{'|'})
		h.Write([]byte(e.ID))
		h.Write([]byte(e.SetID))
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func (r *Room) clone() (*Room, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	var c Room
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// ApplyBatch 执行一批操作。ifQueueVersion 非空时，队列已变化就整批拒绝（stale_queue）。
// dryRun 只预演：返回结果和预演后的队列，不改变房间。
// 返回的事件只在 Applied 时有意义；err 只用于整批层面的错误（非成员、批次过大等）。
func (r *Room) ApplyBatch(a Actor, ops []BatchOp, ifQueueVersion string, dryRun bool, now time.Time) (BatchOutcome, []Event, error) {
	if a.Role == "" {
		return BatchOutcome{}, nil, Errf(CodeForbidden, "不是房间成员")
	}
	if len(ops) == 0 {
		return BatchOutcome{}, nil, Errf(CodeInvalidRequest, "ops 不能为空")
	}
	limit := MaxBatchOps
	if r.ActiveDJ(a.UserID, now) != nil {
		limit = MaxBatchOpsDJ
	}
	if len(ops) > limit {
		return BatchOutcome{}, nil, ErrDetails(CodeInvalidRequest, "一批操作太多", map[string]any{"limit": limit})
	}
	if ifQueueVersion != "" && ifQueueVersion != r.QueueVersion() {
		return BatchOutcome{}, nil, ErrDetails(CodeStaleQueue, "队列已经变了，请重新读取队列再提交", map[string]any{"queue_version": r.QueueVersion()})
	}
	snapshot, err := r.clone()
	if err != nil {
		return BatchOutcome{}, nil, Errf("internal", "无法备份房间状态")
	}

	var evts []Event
	results := make([]BatchResult, len(ops))
	failed := false
	labels := map[string]string{} // 本批新建段落：标签 → set_id
	for i, op := range ops {
		res := BatchResult{Index: i, Op: op.Op}
		var opEvts []Event
		var err error
		switch op.Op {
		case OpAdd:
			if op.Track == nil {
				err = Errf(CodeInvalidRequest, "add 需要曲目")
				break
			}
			setID := ""
			if op.Set != "" {
				setID, err = r.resolveSet(op.Set, labels)
				if err != nil {
					break
				}
			}
			res.Entry, opEvts, err = r.addTrack(a, *op.Track, op.OnBehalfOf, setID, now)
		case OpRemove:
			if op.EntryID == "" {
				err = Errf(CodeInvalidRequest, "remove 需要 entry_id")
				break
			}
			opEvts, err = r.Retract(a, op.EntryID, now)
		case OpReorder:
			opEvts, err = r.ReorderOwn(a, op.EntryIDs, now)
		case OpMove:
			if op.EntryID == "" {
				err = Errf(CodeInvalidRequest, "move 需要 entry_id")
				break
			}
			opEvts, err = r.MoveEntry(a, op.EntryID, op.Position, now)
		default:
			err = Errf(CodeInvalidRequest, "未知操作 %q（可用：add、remove、reorder、move）", op.Op)
		}
		if err != nil {
			failed = true
			res.Entry = nil
			res.Err = asDomainError(err)
		} else {
			evts = append(evts, opEvts...)
		}
		results[i] = res
	}

	out := BatchOutcome{
		Applied: !failed && !dryRun,
		Results: results,
		Queue:   append([]*Entry{}, r.Queue...),
		Current: r.Current,
	}
	out.QueueVersion = r.QueueVersion()
	if !out.Applied {
		*r = *snapshot
		if failed {
			// 失败时这些条目都没有生效，不返回它们，以免调用方拿不存在的 ID 去操作；
			// 队列预览也没有意义，给调用方看现在真实的队列
			for i := range out.Results {
				out.Results[i].Entry = nil
			}
			out.Queue = append([]*Entry{}, r.Queue...)
			out.Current = r.Current
			out.QueueVersion = r.QueueVersion()
		}
		return out, nil, nil
	}
	return out, evts, nil
}

// resolveSet 把 add 的 set 字段解析成 set_id：s_ 开头必须是已有段落；其他是本批标签。
func (r *Room) resolveSet(ref string, labels map[string]string) (string, error) {
	if strings.HasPrefix(ref, "s_") {
		if r.Current != nil && r.Current.SetID == ref {
			return ref, nil
		}
		for _, e := range r.Queue {
			if e.SetID == ref {
				return ref, nil
			}
		}
		if id, ok := labels[ref]; ok {
			return id, nil
		}
		return "", Errf(CodeNotFound, "段落 %s 不存在或已播完", ref)
	}
	if id, ok := labels[ref]; ok {
		return id, nil
	}
	id := NewID("s_")
	labels[ref] = id
	return id, nil
}

func asDomainError(err error) *Error {
	if de, ok := err.(*Error); ok {
		return de
	}
	return Errf("internal", "%v", err)
}
