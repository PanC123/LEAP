/**
 * slave 展示名称的统一解析。
 *
 * 优先级：**自定义名称 > 主机名 > slave id**。
 *
 * 为什么不用 id：id 是 `slv_867ddc3b71c3` 这类内部标识，既难读也无法区分
 * 同一主机上的不同节点；图例里出现它没有任何信息量。
 */

/** SlaveNameSource 是可用于解析名称的最小字段集。 */
export interface SlaveNameSource {
  id: string;
  name?: string;
  hostname?: string;
  label?: string;
}

/**
 * slaveDisplayName 返回 slave 的展示名称。
 *
 * 自定义名称优先；没有自定义名时用主机名；再没有就用 id 兜底。
 */
export function slaveDisplayName(s: SlaveNameSource): string {
  if (s.name && s.name.trim() !== '') {
    return s.name.trim();
  }
  if (s.hostname && s.hostname.trim() !== '') {
    return s.hostname.trim();
  }
  if (s.label && s.label.trim() !== '') {
    return s.label.trim();
  }
  return s.id;
}

/**
 * slaveNameMap 建立 slave id → 展示名称 的映射。
 *
 * 图表图例与 tooltip 统一走这里，避免各处各写一套回落规则。
 */
export function slaveNameMap(slaves: SlaveNameSource[]): Map<string, string> {
  const map = new Map<string, string>();
  for (const s of slaves) {
    map.set(s.id, slaveDisplayName(s));
  }
  return map;
}
