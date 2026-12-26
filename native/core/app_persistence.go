package core

import (
	"errors"
	"fmt"
	"strings"
)

// 剧库落盘上限（0.8.45：32 MiB → 160 MiB）。
//
// 0.8.44 的全量快照一次把 18 个站源灌进来，合起来约 60~70 MiB（网果 5 万部、
// 花果 5.4 万部这类大库占大头），32 MiB 的旧上限直接兜不住：写盘失败 →
// `catalogSaveError` 挂住 → 用户点「同步远程数据源」看到的是存储相关的报错，
// 而且这一轮数据根本没落地。上限放到 160 MiB 留出后续增长空间。
const nativeCatalogMaxBytes = 640 << 20
const nativeSourceMaxBytes = 4 << 20

// 写盘前给临时文件留的余量：先写 `.cache-write-*` 再 rename，瞬时占用约 2 倍。
const nativeWriteHeadroom = 24 << 20

var errNativeCatalogLimit = errors.New("剧库超过本地保存上限")
var errNativeSourceLimit = errors.New("站源任务记录超过本地保存上限（4 MiB），最新记录尚未保存")

// nativeCatalogLimitError 让上限报错带上实际体积，同时保留 errors.Is 语义。
type nativeCatalogLimitError struct{ size int64 }

func (err *nativeCatalogLimitError) Error() string {
	return "剧库超过本地保存上限（" + nativeMegabytes(err.size) + " / 上限 " +
		nativeMegabytes(nativeCatalogMaxBytes) + "），新内容尚未保存"
}

func (err *nativeCatalogLimitError) Is(target error) bool { return target == errNativeCatalogLimit }

// nativeSpaceError 是「磁盘真的没地方了」，和「超过自身上限」区分开，
// 免得用户看到上限报错却不知道该删什么。
type nativeSpaceError struct {
	need int64
	free int64
}

func (err *nativeSpaceError) Error() string {
	return "可用存储空间不足：写入需要约 " + nativeMegabytes(err.need) +
		"，当前剩余 " + nativeMegabytes(err.free) + "，请清理后重试"
}

func nativeMegabytes(size int64) string {
	if size < 0 {
		return "未知"
	}
	value := float64(size) / (1 << 20)
	if value < 10 {
		return fmt.Sprintf("%.1f MB", value)
	}
	return fmt.Sprintf("%.0f MB", value)
}

type nativePersistenceError struct {
	label string
	cause error
}

func (err *nativePersistenceError) Error() string {
	var space *nativeSpaceError
	if errors.Is(err.cause, errNativeCatalogLimit) ||
		errors.Is(err.cause, errNativeSourceLimit) ||
		errors.As(err.cause, &space) {
		return err.cause.Error()
	}
	return err.label + "尚未保存，最新结果仅在本次运行中保留；请检查剩余空间和存储权限后重试保存"
}

func (err *nativePersistenceError) Unwrap() error { return err.cause }

func nativeSaveError(label string, err error) error {
	if err == nil {
		return nil
	}
	return &nativePersistenceError{label: label, cause: err}
}

func joinNativeWarnings(warnings ...string) string {
	seen := map[string]bool{}
	var values []string
	for _, warning := range warnings {
		if warning != "" && !seen[warning] {
			seen[warning] = true
			values = append(values, warning)
		}
	}
	return strings.Join(values, "；")
}

func (engine *nativeEngine) retryCatalogSave() (bool, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.catalogSaveError == nil {
		return false, nil
	}
	return true, engine.writeCatalogDiskLocked()
}

func (engine *nativeEngine) finishCatalogSaveLocked() {
	changed := false
	for source, record := range engine.sourceRecords {
		if record.NeedsSave {
			record.NeedsSave = false
			if !record.Running {
				record.Stage = "已保存，可继续更新"
			}
			engine.sourceRecords[source] = record
			changed = true
		}
	}
	if changed {
		engine.saveSourceRecordsLocked()
	}
}

func (engine *nativeEngine) markCatalogSavePendingLocked() {
	if engine.sourceRecords == nil {
		engine.sourceRecords = map[string]nativeSourceRecord{}
	}
	changed := false
	for key := range engine.catalogs {
		source, _, _ := strings.Cut(key, "|")
		record := engine.sourceRecords[source]
		if !isHuangguoProviderSource(source) || record.NeedsSave {
			continue
		}
		record.NeedsSave = true
		if !record.Running {
			record.Stage = "等待保存"
		}
		engine.sourceRecords[source] = record
		changed = true
	}
	if changed {
		engine.saveSourceRecordsLocked()
	}
}

func (engine *nativeEngine) storageWarningLocked() string {
	var warnings []string
	for _, err := range []error{engine.catalogSaveError, engine.sourceSaveError} {
		if err != nil {
			warnings = append(warnings, err.Error())
		}
	}
	return joinNativeWarnings(warnings...)
}

func (engine *nativeEngine) retrySourceSave(source string) nativeSourceStatus {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.catalogSaveError != nil {
		engine.writeCatalogDiskLocked()
	}
	if engine.sourceSaveError != nil {
		engine.saveSourceRecordsLocked()
	}
	return engine.sourceStatusLocked(source)
}
