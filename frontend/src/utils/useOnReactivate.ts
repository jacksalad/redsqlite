import { useEffect, useRef } from "react";

/**
 * 激活状态的变化是否构成"重新激活"：上一次是非激活、这一次是激活。
 * prev 为 null 表示还没有任何一次记录（刚挂载）——挂载时页面自己会加载，不算。
 */
export function isReactivation(prev: boolean | null, active: boolean): boolean {
  return active && prev === false;
}

/**
 * Tab 保活后页面不再因切换而重新挂载，挂载时的加载不会重跑：
 * 在 Tab 重新激活时调用 fn。fn 经 ref 读取，调用方无需保证其引用稳定。
 */
export function useOnReactivate(active: boolean, fn: () => void) {
  const fnRef = useRef(fn);
  fnRef.current = fn;
  const prevActive = useRef<boolean | null>(null);
  useEffect(() => {
    const reactivated = isReactivation(prevActive.current, active);
    prevActive.current = active;
    if (reactivated) fnRef.current();
  }, [active]);
}
