import type { FilterCondition } from "../types";

/** 行数统计对应的筛选（快速过滤 + 结构化筛选），用于判断一次取数之后要不要重新 COUNT。 */
export function countKeyOf(filter: string, conditions: FilterCondition[] | null | undefined): string {
  return JSON.stringify([filter, conditions ?? []]);
}

/**
 * 取数之后是否重新统计行数。带筛选的 COUNT 是全表扫描，会占住连接拖慢后续操作：
 * 只翻页/改排序时筛选没变、行数不会变，沿用已有统计。筛选变了、还没有可用的统计结果、
 * 调用方明确要求（写操作/刷新之后）、或上一次统计仍在途时才统计。
 *
 * pending：上一次统计还没返回。后端把在途统计一律视为过期，取数请求一到就中断它，
 * 所以这次取数之后必须重新发起，不能沿用旧总数。
 */
export function shouldRecount(
  lastKey: string | null,
  nextKey: string,
  hasTotal: boolean,
  forced = false,
  pending = false,
): boolean {
  if (forced || pending || lastKey !== nextKey) return true;
  return !hasTotal;
}
