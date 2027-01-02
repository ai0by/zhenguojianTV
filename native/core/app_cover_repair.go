package core

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

type nativeCoverNetworkKey struct{}

type nativeCoverRepair struct {
	source  string
	done    chan struct{}
	address string
	err     error
	retryAt time.Time
}

// 0.9.4：只有这些站源有「从详情重新取封面地址」的补齐接口。
// 其余站源（野果、2048、51、91dj、热浪等）走 repair 只会白等一轮超时再拿到
// 「该站源暂无封面补齐接口」，还把修复槽和 512 条冷却表占满，
// 挤掉真正能补齐的站源——表现就是「很多站源封面不加载，重试也没用」。
// 与 rc.16 的 nativeCoverNeedsRepair（按错误类型）叠加使用，双重收窄。
func canRepairCoverSource(drama nativeDrama) bool {
	source, _, valid := splitProviderDramaID(drama.ID)
	if !valid || source == "" {
		source = canonicalProviderSource(drama.Source)
	}
	switch source {
	case sourceHongguo, sourceHuangdou, sourceHuangju, sourceCloudFront,
		sourceHuangguoAI, sourceHuangguoVideo,
		sourceSenlin, source155, sourceNaixx, sourceChangzhang, sourceHeitao, sourceModu, sourceModuR18, sourceTaohua, source91MD, sourceShayu:
		return true
	}
	return false
}

func (cache *nativeCoverCache) load(ctx context.Context, drama nativeDrama, force, manual bool) (string, error) {
	cache.mu.Lock()
	if repair := cache.repairs[drama.ID]; repair != nil && repair.address != "" {
		drama.Cover = repair.address
	}
	cache.mu.Unlock()
	path, err := cache.loadAddress(ctx, drama, force, manual)
	if err == nil || ctx.Err() != nil || !nativeCoverNeedsRepair(err) || !canRepairCoverSource(drama) {
		return path, err
	}
	address, repairErr := cache.repair(ctx, drama, force)
	if repairErr != nil || address == "" || address == drama.Cover {
		return "", err
	}
	drama.Cover = address
	return cache.loadAddress(ctx, drama, force, manual)
}

func (cache *nativeCoverCache) repair(ctx context.Context, drama nativeDrama, force bool) (string, error) {
	cache.mu.Lock()
	if previous := cache.repairs[drama.ID]; previous != nil {
		if previous.retryAt.IsZero() {
			cache.mu.Unlock()
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-previous.done:
				return previous.address, previous.err
			}
		}
		if !force && time.Now().Before(previous.retryAt) {
			cache.mu.Unlock()
			return previous.address, previous.err
		}
	}
	if len(cache.repairs) >= 512 {
		for id, entry := range cache.repairs {
			if !entry.retryAt.IsZero() {
				delete(cache.repairs, id)
				break
			}
		}
		if len(cache.repairs) >= 512 {
			cache.mu.Unlock()
			return "", errors.New("海报正在加载，请稍后重试")
		}
	}
	call := &nativeCoverRepair{source: nativeCoverSourceBucket(drama.Source), done: make(chan struct{})}
	cache.repairs[drama.ID] = call
	cache.mu.Unlock()
	work, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var address string
	var err error
	select {
	case cache.repairSlots <- struct{}{}:
		address, err = cache.downloader.nativeCoverAddress(work, drama)
		<-cache.repairSlots
	case <-work.Done():
		err = work.Err()
	}
	cache.mu.Lock()
	// 0.9.4：修复失败后的冷却从 5 分钟缩到 30 秒。5 分钟太长——瞬时网络失败
	// 之后前端自动重试（1.5s/3s/6s）全被冷却挡回旧错误，用户只能重启 App
	// 等内存里的 repairs 清空，表现就是「图片不加载，重启就正常」。
	call.address, call.err, call.retryAt = address, err, time.Now().Add(30*time.Second)
	close(call.done)
	cache.mu.Unlock()
	return address, err
}

func (engine *nativeEngine) loadCover(ctx context.Context, drama nativeDrama, force, manual bool) (map[string]any, error) {
	engine.mu.Lock()
	for _, cached := range engine.catalogs[drama.Source] {
		if cached.ID == drama.ID && drama.Cover == "" && cached.Cover != "" {
			drama.Cover = cached.Cover
			break
		}
	}
	engine.mu.Unlock()
	path, err := engine.covers.load(ctx, drama, force, manual)
	if err != nil {
		return nil, err
	}
	engine.covers.mu.Lock()
	address := ""
	if entry := engine.covers.repairs[drama.ID]; entry != nil {
		address = entry.address
	}
	engine.covers.mu.Unlock()
	if address != "" && address != drama.Cover {
		engine.saveCoverAddress(drama.ID, address)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	header := make([]byte, 256)
	count, err := file.Read(header)
	if err != nil && err != io.EOF {
		return nil, err
	}
	return map[string]any{"path": path, "heic": isHEICImage(header[:count])}, nil
}

func (engine *nativeEngine) saveCoverAddress(id, address string) {
	engine.mu.Lock()
	changed := false
	for _, ref := range engine.catalogRefsLocked(id) {
		items := engine.catalogs[ref.key]
		if ref.index < len(items) && items[ref.index].ID == id && items[ref.index].Cover != address {
			items[ref.index].Cover = address
			changed = true
		}
	}
	engine.mu.Unlock()
	if changed {
		engine.scheduleCatalogDiskWrite()
	}
}

func (engine *nativeEngine) prepareCover(ctx context.Context, drama nativeDrama) (any, error) {
	result, err := engine.loadCover(ctx, drama, false, false)
	if err != nil {
		return nil, err
	}
	if result["heic"] != true {
		return result, nil
	}
	file, err := os.Open(result["path"].(string))
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(file, nativeCoverMaxBytes+1))
	file.Close()
	if err != nil {
		return nil, err
	}
	image, err := extractHEICImage(data)
	if err != nil {
		return nil, err
	}
	_ = os.MkdirAll(engine.covers.directory, 0o755)
	output, err := os.CreateTemp(engine.covers.directory, ".decode-*.hevc")
	if err != nil {
		return nil, err
	}
	_, writeErr := output.Write(image.data)
	closeErr := output.Close()
	if writeErr != nil || closeErr != nil {
		os.Remove(output.Name())
		return nil, errors.Join(writeErr, closeErr)
	}
	result["input"], result["filters"] = output.Name(), strings.Join(image.filters, ",")
	return result, nil
}
