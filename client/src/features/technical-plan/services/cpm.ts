import type { EngineeringChartOutlineSection, ScheduleTaskItem } from '../../../shared/types';

export interface ComputedScheduleTask {
  task: ScheduleTaskItem;
  index: number;
  duration: number;
  es: number;
  ef: number;
  ls: number;
  lf: number;
  tf: number;
  ff: number;
  isCritical: boolean;
}

export interface CPMResult {
  tasks: ComputedScheduleTask[];
  totalDurationDays: number;
  criticalPathIds: string[];
  criticalPathCodes: string[];
  hasCycle: boolean;
}

export interface AOANode {
  id: number;
  label: string;
  et: number;
  lt: number;
  x: number;
  y: number;
}

export interface AOAEdge {
  from: number;
  to: number;
  taskId: string;
  code: string;
  name: string;
  duration: number;
  isDummy: boolean;
  isCritical: boolean;
}

export interface AOAGraph {
  nodes: AOANode[];
  edges: AOAEdge[];
  width: number;
  height: number;
}

export const DEFAULT_SCHEDULE_TASKS: ScheduleTaskItem[] = [
  { id: 'T1', code: 'A', name: '施工准备与场地移交', duration: 15, predecessors: [], group: '准备阶段' },
  { id: 'T2', code: 'B', name: '主线土方与路基工程', duration: 65, predecessors: ['T1'], group: '主体工程' },
  { id: 'T3', code: 'C', name: '跨河道桥涵及管网施工', duration: 75, predecessors: ['T1'], group: '主体工程' },
  { id: 'T4', code: 'D', name: '路面铺装与交通导改恢复', duration: 70, predecessors: ['T2', 'T3'], group: '路面工程' },
  { id: 'T5', code: 'E', name: '竣工验收与资料归档', duration: 20, predecessors: ['T4'], group: '收尾验收' },
];

export function defaultTaskCode(idx: number): string {
  if (idx < 26) return String.fromCharCode(65 + idx);
  return `A${idx - 25}`;
}

export function computeCPM(tasks: ScheduleTaskItem[]): CPMResult {
  if (!tasks.length) {
    return {
      tasks: [],
      totalDurationDays: 0,
      criticalPathIds: [],
      criticalPathCodes: [],
      hasCycle: false,
    };
  }

  const n = tasks.length;
  const byId = new Map<string, number>();
  const cleaned: ScheduleTaskItem[] = tasks.map((t, i) => {
    const id = (t.id || '').trim() || `T${i + 1}`;
    const code = (t.code || '').trim() || defaultTaskCode(i);
    const duration = Math.max(1, Math.round(Number(t.duration) || 1));
    if (!byId.has(id)) byId.set(id, i);
    return {
      id,
      code,
      name: (t.name || '').trim() || `工序 ${i + 1}`,
      duration,
      predecessors: [...(t.predecessors || [])],
      group: (t.group || '').trim(),
    };
  });

  const preds: number[][] = Array.from({ length: n }, () => []);
  const succs: number[][] = Array.from({ length: n }, () => []);
  const inDegree = new Array<number>(n).fill(0);

  cleaned.forEach((t, i) => {
    const seen = new Set<number>();
    const valid: string[] = [];
    for (const pid of t.predecessors) {
      const pIdx = byId.get((pid || '').trim());
      if (pIdx === undefined || pIdx === i || seen.has(pIdx)) continue;
      seen.add(pIdx);
      preds[i].push(pIdx);
      succs[pIdx].push(i);
      inDegree[i] += 1;
      valid.push(cleaned[pIdx].id);
    }
    t.predecessors = valid;
  });

  const queue: number[] = [];
  for (let i = 0; i < n; i += 1) {
    if (inDegree[i] === 0) queue.push(i);
  }
  const order: number[] = [];
  const visited = new Array<boolean>(n).fill(false);

  while (queue.length > 0) {
    const u = queue.shift()!;
    if (visited[u]) continue;
    visited[u] = true;
    order.push(u);
    for (const v of succs[u]) {
      inDegree[v] -= 1;
      if (inDegree[v] === 0) queue.push(v);
    }
  }

  const hasCycle = order.length < n;
  if (hasCycle) {
    for (let i = 0; i < n; i += 1) {
      if (!visited[i]) order.push(i);
    }
  }

  const rank = new Array<number>(n).fill(0);
  order.forEach((idx, pos) => {
    rank[idx] = pos;
  });

  const computed: ComputedScheduleTask[] = cleaned.map((task, index) => ({
    task,
    index,
    duration: task.duration,
    es: 0,
    ef: 0,
    ls: 0,
    lf: 0,
    tf: 0,
    ff: 0,
    isCritical: false,
  }));

  let totalDays = 0;
  for (const u of order) {
    let es = 0;
    for (const p of preds[u]) {
      if (hasCycle && rank[p] > rank[u]) continue;
      if (computed[p].ef > es) es = computed[p].ef;
    }
    computed[u].es = es;
    computed[u].ef = es + computed[u].duration;
    if (computed[u].ef > totalDays) totalDays = computed[u].ef;
  }

  for (let k = order.length - 1; k >= 0; k -= 1) {
    const u = order[k];
    let lf = totalDays;
    let minSuccES = totalDays;
    let hasValidSucc = false;
    for (const v of succs[u]) {
      if (hasCycle && rank[v] < rank[u]) continue;
      if (!hasValidSucc || computed[v].ls < lf) lf = computed[v].ls;
      if (!hasValidSucc || computed[v].es < minSuccES) minSuccES = computed[v].es;
      hasValidSucc = true;
    }
    computed[u].lf = lf;
    computed[u].ls = lf - computed[u].duration;
    computed[u].tf = computed[u].ls - computed[u].es;
    computed[u].ff = hasValidSucc ? minSuccES - computed[u].ef : totalDays - computed[u].ef;
    computed[u].isCritical = computed[u].tf === 0;
  }

  const criticalPathIds: string[] = [];
  const criticalPathCodes: string[] = [];
  for (const u of order) {
    if (computed[u].isCritical) {
      criticalPathIds.push(computed[u].task.id);
      criticalPathCodes.push(computed[u].task.code);
    }
  }

  return {
    tasks: computed,
    totalDurationDays: totalDays,
    criticalPathIds,
    criticalPathCodes,
    hasCycle,
  };
}

export function normalizeDurationToTarget(tasks: ScheduleTaskItem[], targetDays: number): ScheduleTaskItem[] {
  if (!tasks.length || targetDays <= 0) return tasks;
  const out = tasks.map((t) => ({ ...t, predecessors: [...t.predecessors] }));
  let cpm = computeCPM(out);
  if (cpm.totalDurationDays === targetDays || cpm.totalDurationDays <= 0) return out;

  const scale = targetDays / cpm.totalDurationDays;
  for (const item of out) {
    item.duration = Math.max(1, Math.round(item.duration * scale));
  }

  for (let iter = 0; iter < 64; iter += 1) {
    cpm = computeCPM(out);
    const diff = targetDays - cpm.totalDurationDays;
    if (diff === 0) break;

    if (diff > 0) {
      let best = -1;
      cpm.tasks.forEach((ct, i) => {
        if (ct.isCritical && (best === -1 || out[i].duration > out[best].duration)) {
          best = i;
        }
      });
      if (best === -1) best = 0;
      out[best].duration += diff;
      continue;
    }

    const candidates = cpm.tasks
      .map((ct, i) => ({ ct, i }))
      .filter(({ ct, i }) => ct.isCritical && out[i].duration > 1)
      .sort((a, b) => out[b.i].duration - out[a.i].duration);

    if (!candidates.length) break;
    const idx = candidates[0].i;
    const step = Math.min(-diff, out[idx].duration - 1);
    out[idx].duration -= step;
  }

  return out;
}

export function wouldCreateCycle(tasks: ScheduleTaskItem[], taskId: string, candidatePredId: string): boolean {
  if (taskId === candidatePredId) return true;
  const map = new Map(tasks.map((t) => [t.id, t]));
  const stack = [candidatePredId];
  const visited = new Set<string>();
  while (stack.length) {
    const cur = stack.pop()!;
    if (cur === taskId) return true;
    if (visited.has(cur)) continue;
    visited.add(cur);
    const node = map.get(cur);
    if (node) {
      for (const p of node.predecessors) stack.push(p);
    }
  }
  return false;
}

export function buildAOAGraph(cpm: CPMResult): AOAGraph {
  if (!cpm.tasks.length) {
    return { nodes: [], edges: [], width: 1080, height: 400 };
  }

  const n = cpm.tasks.length;
  const idxById = new Map<string, number>();
  const predsOf: number[][] = Array.from({ length: n }, () => []);
  const succsOf: number[][] = Array.from({ length: n }, () => []);

  cpm.tasks.forEach((ct, i) => idxById.set(ct.task.id, i));
  cpm.tasks.forEach((ct, i) => {
    for (const pid of ct.task.predecessors) {
      const pIdx = idxById.get(pid);
      if (pIdx !== undefined && pIdx !== i) {
        predsOf[i].push(pIdx);
        succsOf[pIdx].push(i);
      }
    }
  });

  let nodeCounter = 0;
  const newNode = (et: number, lt: number) => {
    nodeCounter += 1;
    endTimeByNode.set(nodeCounter, et);
    lateTimeByNode.set(nodeCounter, lt);
    return nodeCounter;
  };
  const endTimeByNode = new Map<number, number>();
  const lateTimeByNode = new Map<number, number>();

  const startNode = newNode(0, 0);
  const taskStart = new Array<number>(n).fill(startNode);
  const taskEnd = cpm.tasks.map((ct) => newNode(ct.ef, ct.lf));

  const usedEdges = new Set<string>();
  const edgeKey = (a: number, b: number) => `${a}->${b}`;
  const edges: AOAEdge[] = [];

  const order = Array.from({ length: n }, (_, i) => i).sort((a, b) => {
    if (cpm.tasks[a].es !== cpm.tasks[b].es) return cpm.tasks[a].es - cpm.tasks[b].es;
    return cpm.tasks[a].ef - cpm.tasks[b].ef;
  });

  const predMergeNode = new Map<string, number>();

  for (const i of order) {
    const ct = cpm.tasks[i];
    const ps = predsOf[i];
    if (ps.length === 0) {
      taskStart[i] = startNode;
    } else if (ps.length === 1) {
      taskStart[i] = taskEnd[ps[0]];
    } else {
      const sig = [...ps].map((p) => cpm.tasks[p].task.id).sort().join('|');
      const existing = predMergeNode.get(sig);
      if (existing !== undefined) {
        taskStart[i] = existing;
      } else {
        let maxEF = 0;
        let minLF = cpm.totalDurationDays;
        for (const p of ps) {
          if (cpm.tasks[p].ef > maxEF) maxEF = cpm.tasks[p].ef;
          if (cpm.tasks[p].lf < minLF) minLF = cpm.tasks[p].lf;
        }
        const merge = newNode(maxEF, minLF);
        predMergeNode.set(sig, merge);
        for (const p of ps) {
          const from = taskEnd[p];
          if (from !== merge && !usedEdges.has(edgeKey(from, merge))) {
            usedEdges.add(edgeKey(from, merge));
            edges.push({
              from,
              to: merge,
              taskId: '',
              code: '',
              name: '',
              duration: 0,
              isDummy: true,
              isCritical: cpm.tasks[p].isCritical && ct.isCritical && cpm.tasks[p].ef === ct.es,
            });
          }
        }
        taskStart[i] = merge;
      }
    }

    let from = taskStart[i];
    const to = taskEnd[i];
    if (usedEdges.has(edgeKey(from, to))) {
      const relay = newNode(ct.es, ct.ls);
      usedEdges.add(edgeKey(from, relay));
      edges.push({
        from,
        to: relay,
        taskId: '',
        code: '',
        name: '',
        duration: 0,
        isDummy: true,
        isCritical: false,
      });
      from = relay;
    }
    usedEdges.add(edgeKey(from, to));
    edges.push({
      from,
      to,
      taskId: ct.task.id,
      code: ct.task.code,
      name: ct.task.name,
      duration: ct.duration,
      isDummy: false,
      isCritical: ct.isCritical,
    });
  }

  const terminals = Array.from({ length: n }, (_, i) => i).filter((i) => succsOf[i].length === 0);
  if (terminals.length > 1) {
    const finalNode = newNode(cpm.totalDurationDays, cpm.totalDurationDays);
    for (const i of terminals) {
      const from = taskEnd[i];
      if (!usedEdges.has(edgeKey(from, finalNode))) {
        usedEdges.add(edgeKey(from, finalNode));
        edges.push({
          from,
          to: finalNode,
          taskId: '',
          code: '',
          name: '',
          duration: 0,
          isDummy: true,
          isCritical: cpm.tasks[i].isCritical,
        });
      }
    }
  }

  const activeSet = new Set<number>();
  for (const e of edges) {
    activeSet.add(e.from);
    activeSet.add(e.to);
  }
  const activeIds = [...activeSet].sort((a, b) => {
    const ea = endTimeByNode.get(a) ?? 0;
    const eb = endTimeByNode.get(b) ?? 0;
    return ea !== eb ? ea - eb : a - b;
  });

  const adj = new Map<number, number[]>();
  const inDeg = new Map<number, number>();
  for (const id of activeIds) inDeg.set(id, 0);
  for (const e of edges) {
    const list = adj.get(e.from) || [];
    list.push(e.to);
    adj.set(e.from, list);
    inDeg.set(e.to, (inDeg.get(e.to) ?? 0) + 1);
  }

  const layerOf = new Map<number, number>();
  const q: number[] = [];
  for (const id of activeIds) {
    if ((inDeg.get(id) ?? 0) === 0) {
      q.push(id);
      layerOf.set(id, 0);
    }
  }
  const topo: number[] = [];
  while (q.length) {
    const u = q.shift()!;
    topo.push(u);
    for (const v of adj.get(u) || []) {
      const nextL = (layerOf.get(u) ?? 0) + 1;
      if (nextL > (layerOf.get(v) ?? 0)) layerOf.set(v, nextL);
      inDeg.set(v, (inDeg.get(v) ?? 0) - 1);
      if (inDeg.get(v) === 0) q.push(v);
    }
  }
  const orderedIds = topo.length === activeIds.length ? topo : activeIds;

  const remap = new Map<number, number>();
  const byLayer = new Map<number, number[]>();
  let maxLayer = 0;
  orderedIds.forEach((oldId, idx) => {
    const newId = idx + 1;
    remap.set(oldId, newId);
    const l = layerOf.get(oldId) ?? 0;
    if (l > maxLayer) maxLayer = l;
    const list = byLayer.get(l) || [];
    list.push(newId);
    byLayer.set(l, list);
  });

  for (const e of edges) {
    e.from = remap.get(e.from)!;
    e.to = remap.get(e.to)!;
  }

  let maxRows = 1;
  byLayer.forEach((list) => {
    if (list.length > maxRows) maxRows = list.length;
  });

  const colSpacing = maxLayer > 6 ? 175 : 200;
  const rowSpacing = 110;
  const padX = 86;
  const padY = 86;
  const width = Math.max(1080, padX * 2 + maxLayer * colSpacing);
  const height = Math.max(400, padY * 2 + (maxRows - 1) * rowSpacing + 76);

  const nodes: AOANode[] = orderedIds.map((oldId) => {
    const num = remap.get(oldId)!;
    const l = layerOf.get(oldId) ?? 0;
    const peers = byLayer.get(l) || [num];
    const rowIdx = Math.max(0, peers.indexOf(num));
    const totalSpan = (peers.length - 1) * rowSpacing;
    return {
      id: num,
      label: String(num),
      et: endTimeByNode.get(oldId) ?? 0,
      lt: lateTimeByNode.get(oldId) ?? 0,
      x: padX + l * colSpacing,
      y: height / 2 - totalSpan / 2 + rowIdx * rowSpacing,
    };
  });

  return { nodes, edges, width, height };
}

export function autoSuggestSectionId(
  sections: EngineeringChartOutlineSection[],
  kind: 'schedule' | 'site_layout',
): string {
  if (!sections.length) return '';
  const keywords = kind === 'schedule'
    ? ['进度计划', '施工进度', '总进度', '工期保证', '工期计划', '进度']
    : ['总平面', '平面布置', '现场布置', '施工平面', '场地布置'];

  for (const kw of keywords) {
    const leaf = sections.find((s) => s.isLeaf && s.title.includes(kw));
    if (leaf) return leaf.id;
    const any = sections.find((s) => s.title.includes(kw));
    if (any) return any.id;
  }
  const firstLeaf = sections.find((s) => s.isLeaf);
  return firstLeaf?.id || sections[0].id;
}
