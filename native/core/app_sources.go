package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type nativeSourceTask struct {
	cancel context.CancelFunc
}

type nativeSourceRecord struct {
	Operation       string               `json:"operation"`
	Running         bool                 `json:"running"`
	Stage           string               `json:"stage"`
	Completed       int                  `json:"completed"`
	Total           int                  `json:"total"`
	Added           int                  `json:"added"`
	Error           string               `json:"error,omitempty"`
	NeedsSave       bool                 `json:"needsSave,omitempty"`
	StartedAt       time.Time            `json:"startedAt"`
	FinishedAt      time.Time            `json:"finishedAt"`
	RetryAt         time.Time            `json:"retryAt"`
	Health          *nativeSourceHealth  `json:"health,omitempty"`
	MetadataChecked map[string]time.Time `json:"metadataChecked,omitempty"`
	MetadataRetryAt map[string]time.Time `json:"metadataRetryAt,omitempty"`
	MetadataCursor  string               `json:"metadataCursor,omitempty"`
}

type nativeSourceStatus struct {
	UnknownVIP   int                 `json:"unknownVip"`
	Source       string              `json:"source"`
	Count        int                 `json:"count"`
	Page         int                 `json:"page"`
	HasMore      bool                `json:"hasMore"`
	UpdatedAt    time.Time           `json:"updatedAt"`
	Operation    string              `json:"operation"`
	Running      bool                `json:"running"`
	Stage        string              `json:"stage"`
	Completed    int                 `json:"completed"`
	Total        int                 `json:"total"`
	Added        int                 `json:"added"`
	Error        string              `json:"error,omitempty"`
	StorageError string              `json:"storageError,omitempty"`
	StartedAt    time.Time           `json:"startedAt"`
	FinishedAt   time.Time           `json:"finishedAt"`
	RetryAt      time.Time           `json:"retryAt"`
	Health       *nativeSourceHealth `json:"health,omitempty"`
}

func (engine *nativeEngine) lockSourceCatalog(ctx context.Context, source string) (func(), error) {
	engine.sourceCatalogMu.Lock()
	if engine.sourceCatalogs == nil {
		engine.sourceCatalogs = map[string]chan struct{}{}
	}
	gate := engine.sourceCatalogs[source]
	if gate == nil {
		capacity := 1
		if catalogDumpNoDiskWrite() {
			// 远端全量采集分类并发 4 路，同源锁放宽到 4，
			// 否则 catalogdump 并发在 core 内被串行化。
			capacity = 4
		}
		gate = make(chan struct{}, capacity)
		engine.sourceCatalogs[source] = gate
	}
	engine.sourceCatalogMu.Unlock()
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (engine *nativeEngine) loadSourceRecords() {
	engine.sourceRecords = map[string]nativeSourceRecord{}
	engine.sourceTasks = map[string]*nativeSourceTask{}
	path := filepath.Join(engine.directory, "sources.json")
	info, err := os.Stat(path)
	if err != nil || info.Size() > nativeSourceMaxBytes {
		return
	}
	body, err := os.ReadFile(path)
	var records map[string]nativeSourceRecord
	if err != nil || json.Unmarshal(body, &records) != nil {
		return
	}
	for source, record := range records {
		if !isHuangguoProviderSource(source) {
			continue
		}
		if record.Running {
			record.Running = false
			record.Stage = "任务已中断"
			record.Error = "上次任务未完成，已保留已更新内容，可重新开始"
		}
		if record.NeedsSave {
			record.NeedsSave = false
			record.Stage = "上次保存未完成"
			record.Error = "已恢复可读取的缓存，请重新更新"
			for key, state := range engine.catalogStates {
				if key == source || strings.HasPrefix(key, source+"|") {
					state.UpdatedAt = time.Time{}
					engine.catalogStates[key] = state
				}
			}
		}
		engine.sourceRecords[source] = record
	}
}

func (engine *nativeEngine) saveSourceRecordsLocked() error {
	body, err := json.Marshal(engine.sourceRecords)
	if err == nil && len(body) > nativeSourceMaxBytes {
		err = errNativeSourceLimit
	}
	if err == nil {
		err = writeNativeCacheFile(filepath.Join(engine.directory, "sources.json"), body)
	}
	engine.sourceSaveError = nativeSaveError("站源任务记录", err)
	return engine.sourceSaveError
}

func (engine *nativeEngine) sourceStatus(source string) nativeSourceStatus {
	source = canonicalProviderSource(source)
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return engine.sourceStatusLocked(source)
}

func (engine *nativeEngine) sourceStatusLocked(source string) nativeSourceStatus {
	record := engine.sourceRecords[source]
	state, found := engine.catalogStates[source]
	warning := engine.storageWarningLocked()
	stage := record.Stage
	unknownVIP := 0
	if source == sourceHuangdou {
		for _, drama := range engine.catalogs[source] {
			if drama.VIP == nil {
				unknownVIP++
			}
		}
	}
	if warning != "" && !record.Running && stage == "已完成" {
		stage = "等待保存"
	}
	// 分片缓存源的数据落在 shard-store，内存 catalogs 只是 overlay；
	// 只数内存会把同步完的站源显示成 0 部，必须取落盘分片总数与 overlay 的较大值。
	count := len(engine.catalogs[source])
	if isShardCacheSource(source) {
		if stored := engine.shardStoreCount(source); stored > count {
			count = stored
		}
	}
	return nativeSourceStatus{Source: source, Count: count, UnknownVIP: unknownVIP, Page: max(1, state.Page), HasMore: !found || state.HasMore,
		UpdatedAt: state.UpdatedAt, Operation: record.Operation, Running: record.Running, Stage: stage,
		Completed: record.Completed, Total: record.Total, Added: record.Added, Error: record.Error,
		StorageError: warning,
		StartedAt:    record.StartedAt, FinishedAt: record.FinishedAt, RetryAt: record.RetryAt, Health: record.Health}
}

func (engine *nativeEngine) changeSourceRecord(source string, change func(*nativeSourceRecord)) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.sourceRecords == nil {
		engine.sourceRecords = map[string]nativeSourceRecord{}
	}
	record := engine.sourceRecords[source]
	change(&record)
	engine.sourceRecords[source] = record
	engine.saveSourceRecordsLocked()
}

// sourceTaskHonorsBackoff 判断某个站源任务是否要守 host 退避（0.8.10）。
//
// 后台资料补齐类任务没有人盯着，站源被 Cloudflare 拦住时应该老实等；
// 而"更新剧库 / 检查链接 / 继续加载分页"都是用户点了才发生的，退避期里
// 直接拒绝只会让用户以为软件卡死，所以放行并顺手清掉退避。
func sourceTaskHonorsBackoff(operation string) bool {
	switch operation {
	case "metadata", "vipMetadata", "retrySave":
		return true
	default:
		return false
	}
}

func (engine *nativeEngine) startSourceTask(source, operation string, drama nativeDrama) (nativeSourceStatus, error) {
	source = canonicalProviderSource(source)
	if !nativeSourceAvailable(source) {
		return nativeSourceStatus{}, errNativeBuildSource
	}
	switch operation {
	case "update", "more", "metadata", "vipMetadata", "check", "checkCatalog", "retrySave":
	default:
		return nativeSourceStatus{}, errors.New("无效的站源操作")
	}
	if operation == "vipMetadata" && source != sourceHuangdou {
		return nativeSourceStatus{}, errors.New("当前站源不需要补齐 VIP 资料")
	}
	if drama.ID != "" && (!nativeDramaAvailable(drama) || sourceFromDramaID(drama.ID) != source) {
		return nativeSourceStatus{}, errNativeBuildSource
	}
	if operation == "retrySave" {
		return engine.retrySourceSave(source), nil
	}
	engine.mu.Lock()
	if engine.sourceTasks == nil {
		engine.sourceTasks = map[string]*nativeSourceTask{}
	}
	if task := engine.sourceTasks[source]; task != nil {
		status := engine.sourceStatusLocked(source)
		engine.mu.Unlock()
		return status, nil
	}
	if engine.sourceRecords == nil {
		engine.sourceRecords = map[string]nativeSourceRecord{}
	}
	previous := engine.sourceRecords[source]
	// 0.8.10：退避期内的**用户主动任务**不再直接拒绝。
	//
	// 用户反馈"失败后一直卡着，去设置里点一次检查链接才好"。原因是上一次
	// 失败挂上了最长 30 分钟的 host 退避，此后连"更新剧库 / 检查链接"这类
	// 明确由用户点出来的任务也会被这一行挡回去，只能干等。
	// 检查链接之所以能救回来，是因为它带 Force 走 `nativeCatalog` 清退避 ——
	// 那就把这个动作提前到任务入口：主动任务直接放行并清退避，等价于"重来一次"。
	// 只有后台资料补齐类任务（metadata / vipMetadata / retrySave）继续守退避，
	// 它们没有用户在场，不该在站源被拦的时候反复打。
	if time.Now().Before(previous.RetryAt) && sourceTaskHonorsBackoff(operation) {
		engine.mu.Unlock()
		return nativeSourceStatus{}, fmt.Errorf("站源暂时暂停请求，请在 %d 秒后重试", max(1, int(time.Until(previous.RetryAt).Seconds()+.999)))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	task := &nativeSourceTask{cancel: cancel}
	engine.sourceTasks[source] = task
	previous.Operation, previous.Running, previous.Stage = operation, true, "准备中"
	previous.Completed, previous.Total, previous.Added = 0, 0, 0
	previous.NeedsSave = false
	previous.Error, previous.StartedAt, previous.FinishedAt, previous.RetryAt = "", time.Now(), time.Time{}, time.Time{}
	engine.sourceRecords[source] = previous
	engine.saveSourceRecordsLocked()
	status := engine.sourceStatusLocked(source)
	engine.mu.Unlock()
	go engine.runSourceTask(ctx, source, operation, drama, task)
	return status, nil
}

func (engine *nativeEngine) cancelSourceTask(source string) nativeSourceStatus {
	source = canonicalProviderSource(source)
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if task := engine.sourceTasks[source]; task != nil {
		task.cancel()
		record := engine.sourceRecords[source]
		record.Stage = "正在停止"
		engine.sourceRecords[source] = record
	}
	return engine.sourceStatusLocked(source)
}

func (engine *nativeEngine) runSourceTask(ctx context.Context, source, operation string, drama nativeDrama, task *nativeSourceTask) {
	var err error
	defer func() {
		if recover() != nil {
			err = errors.New("站源任务处理失败，已保留缓存")
		}
		task.cancel()
		engine.mu.Lock()
		defer engine.mu.Unlock()
		delete(engine.sourceTasks, source)
		record := engine.sourceRecords[source]
		record.Running, record.FinishedAt = false, time.Now()
		record.Stage = "已完成"
		if err != nil {
			record.Stage, record.Error = "未完成", publicError(err).Error()
			var persistence *nativePersistenceError
			if errors.As(err, &persistence) {
				record.NeedsSave, record.Error = engine.catalogSaveError != nil, ""
				record.Stage = "已保存，可继续更新"
				if record.NeedsSave {
					record.Stage = "等待保存"
				}
			}
			if errors.Is(err, context.Canceled) {
				record.Stage, record.Error = "已停止", "已保留更新内容，可稍后继续"
			}
			if errors.Is(err, context.DeadlineExceeded) {
				// 0.2.27：分批更新改为前端自动续批（用户反馈第 3 条），
				// 到时间上限只是"本批结束"，不是失败。
				// 因此这里不再标记为"未完成/错误"，而是标记为"可继续"，
				// 由前端在检测到 hasMore 时自动发起下一批。
				record.Stage = "可继续更新"
				// 0.6.11 修正（用户反馈"黄剧源会出现更新已到时间上限，已保存进度，
				// 怎么回事，是更新超时吗"）：
				//
				// 原文案"本次更新已到时间上限，已保存进度"写在 `record.Error` 里，
				// 前端按错误样式展示，看起来像报错。但它**不是错误**，而是
				// "本批跑满 10 分钟（`app_sources.go` 的分批上限）、已存盘、可继续"，
				// 属正常的分批续跑。改成中性描述，并去掉"时间上限"这种
				// 容易让人误解为"超时失败"的措辞。
				record.Error = "已更新一批，可继续更新剩余内容"
			}
			var backoff *requestBackoff
			if errors.As(err, &backoff) {
				record.RetryAt = backoff.until
			}
		}
		engine.sourceRecords[source] = record
		engine.saveSourceRecordsLocked()
	}()
	if operation == "check" || operation == "checkCatalog" {
		err = engine.checkSource(ctx, source, drama, operation == "check")
	} else {
		ctx = context.WithValue(ctx, backgroundCatalogKey{}, true)
		err = engine.updateSource(ctx, source, operation)
	}
}

func (engine *nativeEngine) updateSource(ctx context.Context, source, operation string) error {
	before := engine.nativeCached(source)
	count := len(before.Items)
	defer func() {
		after := len(engine.nativeCached(source).Items)
		engine.changeSourceRecord(source, func(record *nativeSourceRecord) { record.Added = max(0, after-count) })
	}()
	if operation == "update" {
		engine.changeSourceRecord(source, func(record *nativeSourceRecord) { record.Stage = "查找新剧" })
		page, err := engine.nativeCatalog(ctx, nativeInput{Source: source, Page: 1, Force: true})
		if err != nil {
			return err
		}
		if page.Warning != "" {
			if page.saveError != nil {
				return page.saveError
			}
			return errors.New(page.Warning)
		}
	}
	if operation == "more" || operation == "update" && before.HasMore && len(before.Items) > 0 {
		engine.changeSourceRecord(source, func(record *nativeSourceRecord) { record.Stage = "继续加载历史分页" })
		current := engine.nativeCached(source)
		if current.HasMore {
			next := current.Page + 1
			if len(current.Items) == 0 {
				next = 1
			}
			page, err := engine.nativeCatalog(ctx, nativeInput{Source: source, Page: next, Force: true})
			if err != nil {
				return err
			}
			if page.Warning != "" {
				if page.saveError != nil {
					return page.saveError
				}
				return errors.New(page.Warning)
			}
		}
	}
	if operation == "more" {
		return nil
	}
	items := engine.nativeCached(source).Items
	var pending []nativeDrama
	engine.mu.Lock()
	record := engine.sourceRecords[source]
	start := 0
	for index, drama := range items {
		if drama.ID == record.MetadataCursor {
			start = index + 1
			break
		}
	}
	for scanned := 0; scanned < len(items); scanned++ {
		drama := items[(start+scanned)%len(items)]
		if len(pending) >= 8 {
			break
		}
		if operation == "vipMetadata" && drama.VIP != nil {
			continue
		}
		if operation != "vipMetadata" && time.Since(record.MetadataChecked[drama.ID]) < 24*time.Hour {
			continue
		}
		if time.Now().Before(record.MetadataRetryAt[drama.ID]) {
			continue
		}
		if operation == "metadata" || operation == "vipMetadata" || drama.Episodes <= 0 || drama.Description == "" || source == sourceHuangdou && drama.VIP == nil {
			pending = append(pending, drama)
		}
		// 分批大小（0.2.26 下调）：原先为 8 部/批。
		// 站源资料补齐每部都要请求详情（可能还含镜像竞速），耗时波动大，
		// 8 部容易在旧的 3 分钟超时内跑不完而被中断（真机表现为
		// “context deadline exceeded / 本次站源任务超时”）。
		// 改为 4 部/批：每批更快返回、进度更平稳，配合已延长的超时，
		// 大幅降低单次超时概率；未完成的剧集由下一轮继续（MetadataCursor 已记录）。
		if len(pending) >= 4 {
			break
		}
	}
	engine.mu.Unlock()
	engine.changeSourceRecord(source, func(record *nativeSourceRecord) {
		record.Stage, record.Completed, record.Total = "补齐剧集资料", 0, len(pending)
	})
	var failures []error
	for index, drama := range pending {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		result, err := engine.nativeDetail(ctx, drama)
		unknownVIP := false
		if err == nil {
			fresh := result.(map[string]any)["drama"].(nativeDrama)
			var metadataErr error
			if nativeNeedsExtraMetadata(fresh) {
				fresh, metadataErr = engine.nativeExtraMetadata(ctx, fresh)
			}
			unknownVIP = source == sourceHuangdou && fresh.VIP == nil
			engine.mu.Lock()
			engine.catalogs[source] = mergeNativeCatalog(engine.catalogs[source], []nativeDrama{fresh})
			for key, items := range engine.catalogs {
				if !strings.HasPrefix(key, source+"|") {
					continue
				}
				for index := range items {
					if items[index].ID == fresh.ID {
						items[index] = mergeNativeDrama(items[index], fresh)
					}
				}
			}
			err = engine.writeCatalogDiskLocked()
			engine.mu.Unlock()
			if err == nil {
				err = metadataErr
			}
		}
		engine.changeSourceRecord(source, func(record *nativeSourceRecord) {
			record.Completed = index + 1
			record.MetadataCursor = drama.ID
			if err == nil {
				if record.MetadataChecked == nil {
					record.MetadataChecked = map[string]time.Time{}
				}
				record.MetadataChecked[drama.ID] = time.Now()
				delete(record.MetadataRetryAt, drama.ID)
				if unknownVIP {
					if record.MetadataRetryAt == nil {
						record.MetadataRetryAt = map[string]time.Time{}
					}
					record.MetadataRetryAt[drama.ID] = time.Now().Add(5 * time.Minute)
				}
			} else if ctx.Err() == nil {
				if record.MetadataRetryAt == nil {
					record.MetadataRetryAt = map[string]time.Time{}
				}
				retry := 5 * time.Minute
				if strings.Contains(err.Error(), "404") {
					retry = 24 * time.Hour
				}
				record.MetadataRetryAt[drama.ID] = time.Now().Add(retry)
			}
		})
		if err != nil {
			var persistence *nativePersistenceError
			if errors.As(err, &persistence) {
				return err
			}
			failures = append(failures, err)
			var backoff *requestBackoff
			if errors.As(err, &backoff) || len(failures) >= 2 {
				break
			}
		}
	}
	return errors.Join(failures...)
}
