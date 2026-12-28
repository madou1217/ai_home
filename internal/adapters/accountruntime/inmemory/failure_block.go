package inmemory

import "time"

// failureBlock 保存上游失败观察到的硬阻塞位与复核时刻。
//
// 一次失败只是一次观察，不是真相源：普通硬阻塞到复核时刻就失效（读取时惰性判断，
// 不需要定时器），下一次请求重新验证，仍失败再按新观察计时。凭据阻塞例外：上游已明确
// 拒绝当前凭据，只有凭据更新或账号探测成功才解除，不随时间自动失效。
// 真相源推导出的阻塞（额度快照投影）保存在 accountBlocks / modelBlocks 里，
// 不经过这里，也不会随时间失效。
type failureBlock struct {
	set        blockSet
	persistent blockSet
	recheckAt  time.Time
}

// activeAt 返回 now 时仍生效的阻塞位；普通位到了复核时刻失效，持久位始终生效。
func (block failureBlock) activeAt(now time.Time) blockSet {
	if block.set == 0 {
		return 0
	}
	active := block.set & block.persistent
	if now.Before(block.recheckAt) {
		active |= block.set &^ block.persistent
	}
	return active
}

// observe 记录一次新的有限时间失败观察。
//
// 旧观察仍生效时合并阻塞位，复核时刻只往后推（更短的新观察不能提前一个更晚的恢复提示）；
// 旧观察已到期则不再作数，从这次观察重新开始。
func (block failureBlock) observe(
	bit blockSet,
	now time.Time,
	recheckAt time.Time,
) failureBlock {
	return block.observeBits(bit, now, recheckAt, 0)
}

// observePersistent 记录一个必须显式恢复的阻塞位，不参与复核时刻判定。
func (block failureBlock) observePersistent(bit blockSet, now time.Time) failureBlock {
	return block.observeBits(bit, now, time.Time{}, bit)
}

func (block failureBlock) observeBits(
	bit blockSet,
	now time.Time,
	recheckAt time.Time,
	persistent blockSet,
) failureBlock {
	if block.activeAt(now) == 0 {
		return failureBlock{set: bit, persistent: persistent, recheckAt: recheckAt}
	}
	next := failureBlock{
		set:        block.set.add(bit),
		persistent: block.persistent.add(persistent),
		recheckAt:  block.recheckAt,
	}
	if next.set&^next.persistent == 0 {
		next.recheckAt = time.Time{}
	} else if recheckAt.After(next.recheckAt) {
		next.recheckAt = recheckAt
	}
	return next
}

// clear 返回移除指定阻塞位后的观察。
func (block failureBlock) clear(bit blockSet) failureBlock {
	block.set = block.set.clear(bit)
	block.persistent = block.persistent.clear(bit)
	if block.set&^block.persistent == 0 {
		block.recheckAt = time.Time{}
	}
	return block
}
