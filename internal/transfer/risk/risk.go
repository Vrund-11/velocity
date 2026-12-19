package risk

import (
	"context"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// velocityScript atomically prunes events older than windowMs, counts & sums the 1h window,
// and appends the current transfer member "<id>:<amount>" scored by unix ms.
var velocityScript = redis.NewScript(`
local key = KEYS[1]
local nowMs = tonumber(ARGV[1])
local cutoffMs = nowMs - tonumber(ARGV[2])
local member = ARGV[3]
local ttlMs = tonumber(ARGV[2])

redis.call('ZREMRANGEBYSCORE', key, '-inf', cutoffMs)
local members = redis.call('ZRANGE', key, 0, -1)
local sum = 0
local cnt = 0
for _, m in ipairs(members) do
  local sep = string.find(m, ':', 1, true)
  if sep then
    local amt = tonumber(string.sub(m, sep + 1)) or 0
    sum = sum + amt
  end
  cnt = cnt + 1
end

redis.call('ZADD', key, nowMs, member)
redis.call('PEXPIRE', key, ttlMs)
return {cnt + 1, sum}
`)

type Config struct {
	ReviewAmount    int64
	DenyAmount      int64
	HourlyMaxCount  int64
	HourlyMaxAmount int64
}

func DefaultConfig() Config {
	return Config{
		ReviewAmount:    100000,  // $1,000.00
		DenyAmount:      5000000, // $50,000.00
		HourlyMaxCount:  200,
		HourlyMaxAmount: 1000000, // $10,000.00
	}
}

type Result struct {
	Decision string
	Reasons  []string
}

type Engine struct {
	rc  *redis.Client
	cfg Config
}

func NewEngine(rc *redis.Client, cfg Config) *Engine {
	return &Engine{rc: rc, cfg: cfg}
}

// Evaluate checks single-tx and 1h Redis sliding-window velocity rules.
// If Redis is unavailable or errors, it fails safely to "review" rather than allowing blind drain.
func (e *Engine) Evaluate(ctx context.Context, userID, transferID uuid.UUID, amount int64) Result {
	if amount >= e.cfg.DenyAmount {
		return Result{Decision: "deny", Reasons: []string{"amount_exceeds_deny_limit"}}
	}

	var reasons []string
	if amount >= e.cfg.ReviewAmount {
		reasons = append(reasons, "amount_exceeds_review_threshold")
	}

	if e.rc == nil {
		reasons = append(reasons, "redis_unavailable")
		return Result{Decision: "review", Reasons: reasons}
	}

	rCtx, cancel := context.WithTimeout(ctx, 1*time.Second)
	defer cancel()
	nowMs := time.Now().UTC().UnixMilli()
	windowMs := int64(time.Hour / time.Millisecond)
	key := "risk:vel:" + userID.String()
	member := transferID.String() + ":" + strconv.FormatInt(amount, 10)

	vals, err := velocityScript.Run(rCtx, e.rc, []string{key}, nowMs, windowMs, member).Int64Slice()
	if err != nil || len(vals) < 2 {
		reasons = append(reasons, "redis_unavailable")
		return Result{Decision: "review", Reasons: reasons}
	}

	hourlyCnt := vals[0]
	hourlySum := vals[1] + amount
	if hourlyCnt > e.cfg.HourlyMaxCount {
		reasons = append(reasons, "hourly_count_exceeded")
	}
	if hourlySum > e.cfg.HourlyMaxAmount {
		reasons = append(reasons, "hourly_volume_exceeded")
	}

	if len(reasons) > 0 {
		return Result{Decision: "review", Reasons: reasons}
	}
	return Result{Decision: "allow", Reasons: []string{}}
}
