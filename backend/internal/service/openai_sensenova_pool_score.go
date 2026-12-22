package service

import (
	"errors"
	"sync"
	"time"
)

// 只有明确的商汤资源池信号才从账号整体健康度中分离。通用 TPM/RPM
// 可以延续单次请求的退避，但不能据此改变跨请求的错误归因。
func isSenseNovaPoolFailure(account *Account, err error) bool {
	var failure *UpstreamFailoverError
	return errors.As(err, &failure) && failure != nil &&
		matchesSenseNovaPoolLimit(account, failure, false) &&
		isOpenAIRPMTPMRateLimit(failure.ResponseBody)
}

// 每个账号只保留近期确实收到过资源池拒绝的模型。容量限制用于约束内存，
// 不限制可调用的模型数。过期或淘汰只移除排序信号，不改写模型冷却。
const (
	senseNovaPoolScoreCapacity = 16
	senseNovaPoolScoreTTL      = 5 * time.Minute
)

type senseNovaPoolScore struct {
	model   string
	rate    float64
	lastHit time.Time
}

type senseNovaPoolScores struct {
	mu      sync.Mutex
	entries []senseNovaPoolScore
}

func (s *openAIAccountRuntimeStat) recordPoolResult(model string, success bool) {
	p := s.poolScores.Load()
	if p == nil {
		if success {
			return
		}
		s.poolScores.CompareAndSwap(nil, &senseNovaPoolScores{})
		p = s.poolScores.Load()
	}
	model = normalizeOpenAIAccountModelTransientModel(model)
	if model == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	oldest := 0
	for i := range p.entries {
		entry := &p.entries[i]
		if entry.model == model {
			if now.Sub(entry.lastHit) >= senseNovaPoolScoreTTL {
				entry.rate = 0
			}
			entry.rate *= 1 - openAISchedulerEWMAAlpha
			if !success {
				entry.rate += openAISchedulerEWMAAlpha
				entry.lastHit = now
			}
			return
		}
		if entry.lastHit.Before(p.entries[oldest].lastHit) {
			oldest = i
		}
	}
	if success {
		return
	}
	score := senseNovaPoolScore{model: model, rate: openAISchedulerEWMAAlpha, lastHit: now}
	if len(p.entries) < senseNovaPoolScoreCapacity {
		p.entries = append(p.entries, score)
	} else {
		p.entries[oldest] = score
	}
}

// 只为已有资源池记录的账号解析映射，避免给普通调度增加解析开销。
type senseNovaPoolTarget struct {
	account        *Account
	requestedModel string
	requireCompact bool
}

func (p *senseNovaPoolScores) rate(target senseNovaPoolTarget) float64 {
	if !isSenseNovaAPIKey(target.account) {
		return 0
	}
	model := resolveOpenAIAccountUpstreamModelForRequest(target.account, target.requestedModel, target.requireCompact)
	model = normalizeOpenAIAccountModelTransientModel(model)
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, entry := range p.entries {
		if entry.model == model && time.Since(entry.lastHit) < senseNovaPoolScoreTTL {
			return entry.rate
		}
	}
	return 0
}
