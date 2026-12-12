package charts

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// ComputedTask 表示经过 CPM 关键线路法计算后的单条工序指标。
type ComputedTask struct {
	Task       ScheduleTask
	Index      int
	Duration   int
	ES         int
	EF         int
	LS         int
	LF         int
	TF         int // 总时差
	FF         int // 自由时差
	IsCritical bool
}

// CPMResult 是完整施工进度计划的 CPM 计算结果。
type CPMResult struct {
	Tasks             []ComputedTask
	TotalDurationDays int
	CriticalPathIDs   []string
	CriticalPathCodes []string
	HasCycle          bool
}

// ComputeCPM 对施工工序表执行关键线路法（ES/EF/LS/LF/TF/FF）计算，并自动剥离环路保证稳定性。
func ComputeCPM(tasks []ScheduleTask) CPMResult {
	if len(tasks) == 0 {
		return CPMResult{}
	}

	n := len(tasks)
	byID := make(map[string]int, n)
	cleaned := make([]ScheduleTask, n)
	for i, t := range tasks {
		id := strings.TrimSpace(t.ID)
		if id == "" {
			id = fmt.Sprintf("T%d", i+1)
		}
		code := strings.TrimSpace(t.Code)
		if code == "" {
			code = defaultTaskCode(i)
		}
		dur := t.Duration
		if dur < 1 {
			dur = 1
		}
		cleaned[i] = ScheduleTask{
			ID:           id,
			Code:         code,
			Name:         strings.TrimSpace(t.Name),
			Duration:     dur,
			Predecessors: append([]string(nil), t.Predecessors...),
			Group:        strings.TrimSpace(t.Group),
		}
		if _, dup := byID[id]; !dup {
			byID[id] = i
		}
	}

	// 构建邻接表并去重合法紧前关系
	preds := make([][]int, n)
	succs := make([][]int, n)
	inDegree := make([]int, n)
	for i := range cleaned {
		seenPred := make(map[int]bool)
		validPredIDs := make([]string, 0, len(cleaned[i].Predecessors))
		for _, pid := range cleaned[i].Predecessors {
			pIdx, ok := byID[strings.TrimSpace(pid)]
			if !ok || pIdx == i || seenPred[pIdx] {
				continue
			}
			seenPred[pIdx] = true
			preds[i] = append(preds[i], pIdx)
			succs[pIdx] = append(succs[pIdx], i)
			inDegree[i]++
			validPredIDs = append(validPredIDs, cleaned[pIdx].ID)
		}
		cleaned[i].Predecessors = validPredIDs
	}

	// Kahn 拓扑排序
	queue := make([]int, 0, n)
	for i := 0; i < n; i++ {
		if inDegree[i] == 0 {
			queue = append(queue, i)
		}
	}
	order := make([]int, 0, n)
	visited := make([]bool, n)
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		if visited[u] {
			continue
		}
		visited[u] = true
		order = append(order, u)
		for _, v := range succs[u] {
			inDegree[v]--
			if inDegree[v] == 0 {
				queue = append(queue, v)
			}
		}
	}

	hasCycle := len(order) < n
	if hasCycle {
		// 存在环路时按原始顺序补齐未入列节点并忽略回边，防止死循环
		for i := 0; i < n; i++ {
			if !visited[i] {
				order = append(order, i)
			}
		}
	}

	rank := make([]int, n)
	for pos, idx := range order {
		rank[idx] = pos
	}

	// 正推 ES / EF
	computed := make([]ComputedTask, n)
	totalDays := 0
	for i := range cleaned {
		computed[i] = ComputedTask{
			Task:     cleaned[i],
			Index:    i,
			Duration: cleaned[i].Duration,
		}
	}
	for _, u := range order {
		es := 0
		for _, p := range preds[u] {
			if hasCycle && rank[p] > rank[u] {
				continue
			}
			if computed[p].EF > es {
				es = computed[p].EF
			}
		}
		computed[u].ES = es
		computed[u].EF = es + computed[u].Duration
		if computed[u].EF > totalDays {
			totalDays = computed[u].EF
		}
	}

	// 逆推 LS / LF / TF / FF
	for k := len(order) - 1; k >= 0; k-- {
		u := order[k]
		lf := totalDays
		minSuccES := totalDays
		hasValidSucc := false
		for _, v := range succs[u] {
			if hasCycle && rank[v] < rank[u] {
				continue
			}
			if !hasValidSucc || computed[v].LS < lf {
				lf = computed[v].LS
			}
			if !hasValidSucc || computed[v].ES < minSuccES {
				minSuccES = computed[v].ES
			}
			hasValidSucc = true
		}
		computed[u].LF = lf
		computed[u].LS = lf - computed[u].Duration
		computed[u].TF = computed[u].LS - computed[u].ES
		if hasValidSucc {
			computed[u].FF = minSuccES - computed[u].EF
		} else {
			computed[u].FF = totalDays - computed[u].EF
		}
		computed[u].IsCritical = computed[u].TF == 0
	}

	critIDs := make([]string, 0)
	critCodes := make([]string, 0)
	for _, u := range order {
		if computed[u].IsCritical {
			critIDs = append(critIDs, computed[u].Task.ID)
			critCodes = append(critCodes, computed[u].Task.Code)
		}
	}

	return CPMResult{
		Tasks:             computed,
		TotalDurationDays: totalDays,
		CriticalPathIDs:   critIDs,
		CriticalPathCodes: critCodes,
		HasCycle:          hasCycle,
	}
}

// NormalizeDurationToTarget 将工序表总工期精确对齐到招标锁定的合同工期（targetDays > 0）。
func NormalizeDurationToTarget(tasks []ScheduleTask, targetDays int) []ScheduleTask {
	if targetDays <= 0 || len(tasks) == 0 {
		return tasks
	}
	out := make([]ScheduleTask, len(tasks))
	copy(out, tasks)

	cpm := ComputeCPM(out)
	if cpm.TotalDurationDays == targetDays || cpm.TotalDurationDays <= 0 {
		return out
	}

	// 先按比例缩放所有工序天数，保留至少 1 天
	scale := float64(targetDays) / float64(cpm.TotalDurationDays)
	for i := range out {
		scaled := int(math.Round(float64(out[i].Duration) * scale))
		if scaled < 1 {
			scaled = 1
		}
		out[i].Duration = scaled
	}

	// 微调关键线路工序直至总工期严格等于 targetDays（最多迭代 64 次防死锁）
	for iter := 0; iter < 64; iter++ {
		cpm = ComputeCPM(out)
		diff := targetDays - cpm.TotalDurationDays
		if diff == 0 {
			break
		}
		if diff > 0 {
			// 增加一条工期最长的关键工序时长，保证恰好增加 diff 天
			best := -1
			for i, ct := range cpm.Tasks {
				if ct.IsCritical && (best == -1 || out[i].Duration > out[best].Duration) {
					best = i
				}
			}
			if best == -1 {
				best = 0
			}
			out[best].Duration += diff
			continue
		}

		// diff < 0：缩短可压缩的关键工序（每次缩减步长不超过该工序剩余可减量）
		reduced := false
		// 优先缩短非紧前瓶颈、自身持续时间较长的关键工序
		candidates := make([]int, 0)
		for i, ct := range cpm.Tasks {
			if ct.IsCritical && out[i].Duration > 1 {
				candidates = append(candidates, i)
			}
		}
		sort.Slice(candidates, func(a, b int) bool {
			return out[candidates[a]].Duration > out[candidates[b]].Duration
		})
		for _, idx := range candidates {
			canCut := out[idx].Duration - 1
			step := -diff
			if step > canCut {
				step = canCut
			}
			if step > 0 {
				out[idx].Duration -= step
				reduced = true
				break
			}
		}
		if !reduced {
			break
		}
	}

	return out
}

func defaultTaskCode(idx int) string {
	if idx < 26 {
		return string(rune('A' + idx))
	}
	return fmt.Sprintf("A%d", idx-25)
}

// AOANode 表示双代号网络图中的事件节点（圆圈节点 ①、②...）。
type AOANode struct {
	ID    int
	Label string
	ET    int
	LT    int
	X     float64
	Y     float64
}

// AOAEdge 表示双代号网络图中的工作箭线（实工作或虚箭线）。
type AOAEdge struct {
	From       int
	To         int
	TaskID     string
	Code       string
	Name       string
	Duration   int
	IsDummy    bool
	IsCritical bool
}

// AOAGraph 表示完整的双代号网络图拓扑与几何布局。
type AOAGraph struct {
	Nodes  []AOANode
	Edges  []AOAEdge
	Width  float64
	Height float64
}

// BuildAOAGraph 从 CPM 结果构建规范的双代号网络图（AOA：事件节点 + 实箭线 + 虚箭线）。
func BuildAOAGraph(cpm CPMResult) AOAGraph {
	if len(cpm.Tasks) == 0 {
		return AOAGraph{Width: 1120, Height: 420}
	}

	n := len(cpm.Tasks)
	// 建立 taskID -> computed index 映射与后继计数
	idxByID := make(map[string]int, n)
	succsOf := make([][]int, n)
	predsOf := make([][]int, n)
	for i, ct := range cpm.Tasks {
		idxByID[ct.Task.ID] = i
	}
	for i, ct := range cpm.Tasks {
		for _, pid := range ct.Task.Predecessors {
			if pIdx, ok := idxByID[pid]; ok && pIdx != i {
				predsOf[i] = append(predsOf[i], pIdx)
				succsOf[pIdx] = append(succsOf[pIdx], i)
			}
		}
	}

	// 为节点分配临时 ID
	nodeCounter := 0
	newNode := func(et, lt int) int {
		nodeCounter++
		return nodeCounter
	}

	startNode := newNode(0, 0)
	taskStart := make([]int, n)
	taskEnd := make([]int, n)
	endTimeByNode := map[int]int{startNode: 0}
	lateTimeByNode := map[int]int{startNode: 0}

	// 每个任务先分配独立完成节点
	for i, ct := range cpm.Tasks {
		en := newNode(ct.EF, ct.LF)
		taskEnd[i] = en
		endTimeByNode[en] = ct.EF
		lateTimeByNode[en] = ct.LF
	}

	type edgeKey struct{ from, to int }
	usedEdges := make(map[edgeKey]bool)
	edges := make([]AOAEdge, 0, n*2)

	// 按 EF 拓扑序连接：单紧前优先直接复用节点；多紧前择主节点并用虚箭线汇入
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		if cpm.Tasks[order[a]].ES != cpm.Tasks[order[b]].ES {
			return cpm.Tasks[order[a]].ES < cpm.Tasks[order[b]].ES
		}
		return cpm.Tasks[order[a]].EF < cpm.Tasks[order[b]].EF
	})

	// 记录哪些任务的完成节点已被"独占合并"作为下游唯一起点
	predMergeNode := make(map[string]int)

	for _, i := range order {
		ct := cpm.Tasks[i]
		ps := predsOf[i]
		if len(ps) == 0 {
			taskStart[i] = startNode
		} else if len(ps) == 1 {
			taskStart[i] = taskEnd[ps[0]]
		} else {
			// 多紧前：先看同一组紧前签名是否已有汇合节点
			sortedIDs := make([]string, len(ps))
			for k, pIdx := range ps {
				sortedIDs[k] = cpm.Tasks[pIdx].Task.ID
			}
			sort.Strings(sortedIDs)
			sig := strings.Join(sortedIDs, "|")
			if existing, ok := predMergeNode[sig]; ok {
				taskStart[i] = existing
			} else {
				// 找 EF 最大的紧前作为主干，若它没有仅依赖它的单分支风险则新建统一汇合节点更规范
				maxEF := 0
				minLS := cpm.TotalDurationDays
				for _, pIdx := range ps {
					if cpm.Tasks[pIdx].EF > maxEF {
						maxEF = cpm.Tasks[pIdx].EF
					}
					if cpm.Tasks[pIdx].LF < minLS {
						minLS = cpm.Tasks[pIdx].LF
					}
				}
				merge := newNode(maxEF, minLS)
				predMergeNode[sig] = merge
				endTimeByNode[merge] = maxEF
				lateTimeByNode[merge] = minLS
				for _, pIdx := range ps {
					from := taskEnd[pIdx]
					if from != merge && !usedEdges[edgeKey{from, merge}] {
						usedEdges[edgeKey{from, merge}] = true
						edges = append(edges, AOAEdge{
							From:       from,
							To:         merge,
							IsDummy:    true,
							IsCritical: cpm.Tasks[pIdx].IsCritical && cpm.Tasks[i].IsCritical && cpm.Tasks[pIdx].EF == cpm.Tasks[i].ES,
						})
					}
				}
				taskStart[i] = merge
			}
		}

		// 若同一 (from, to) 已有实工作或虚工作（避免重号），插入中转虚工作节点
		from, to := taskStart[i], taskEnd[i]
		if usedEdges[edgeKey{from, to}] {
			relay := newNode(ct.ES, ct.LS)
			endTimeByNode[relay] = ct.ES
			lateTimeByNode[relay] = ct.LS
			usedEdges[edgeKey{from, relay}] = true
			edges = append(edges, AOAEdge{
				From:       from,
				To:         relay,
				IsDummy:    true,
				IsCritical: false,
			})
			from = relay
		}
		usedEdges[edgeKey{from, to}] = true
		edges = append(edges, AOAEdge{
			From:       from,
			To:         to,
			TaskID:     ct.Task.ID,
			Code:       ct.Task.Code,
			Name:       ct.Task.Name,
			Duration:   ct.Duration,
			IsDummy:    false,
			IsCritical: ct.IsCritical,
		})
	}

	// 将所有无后继的终点汇总到单一终点节点（仅当存在多个终点时）
	terminalTasks := make([]int, 0)
	for i := 0; i < n; i++ {
		if len(succsOf[i]) == 0 {
			terminalTasks = append(terminalTasks, i)
		}
	}
	if len(terminalTasks) > 1 {
		finalNode := newNode(cpm.TotalDurationDays, cpm.TotalDurationDays)
		endTimeByNode[finalNode] = cpm.TotalDurationDays
		lateTimeByNode[finalNode] = cpm.TotalDurationDays
		for _, i := range terminalTasks {
			from := taskEnd[i]
			if !usedEdges[edgeKey{from, finalNode}] {
				usedEdges[edgeKey{from, finalNode}] = true
				edges = append(edges, AOAEdge{
					From:       from,
					To:         finalNode,
					IsDummy:    true,
					IsCritical: cpm.Tasks[i].IsCritical,
				})
			}
		}
	}

	// 收集活跃节点并按 (ET, ID) 拓扑重编号 1..M
	activeSet := make(map[int]bool)
	for _, e := range edges {
		activeSet[e.From] = true
		activeSet[e.To] = true
	}
	activeIDs := make([]int, 0, len(activeSet))
	for id := range activeSet {
		activeIDs = append(activeIDs, id)
	}
	sort.Slice(activeIDs, func(a, b int) bool {
		ea, eb := endTimeByNode[activeIDs[a]], endTimeByNode[activeIDs[b]]
		if ea != eb {
			return ea < eb
		}
		return activeIDs[a] < activeIDs[b]
	})

	// 基于最长路径层级计算水平层（保证每条边严格从左向右，不拥挤）
	adj := make(map[int][]int)
	inDeg := make(map[int]int)
	for _, id := range activeIDs {
		inDeg[id] = 0
	}
	for _, e := range edges {
		adj[e.From] = append(adj[e.From], e.To)
		inDeg[e.To]++
	}
	layerOf := make(map[int]int)
	q := make([]int, 0)
	for _, id := range activeIDs {
		if inDeg[id] == 0 {
			q = append(q, id)
			layerOf[id] = 0
		}
	}
	topoNodes := make([]int, 0, len(activeIDs))
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		topoNodes = append(topoNodes, u)
		for _, v := range adj[u] {
			if layerOf[u]+1 > layerOf[v] {
				layerOf[v] = layerOf[u] + 1
			}
			inDeg[v]--
			if inDeg[v] == 0 {
				q = append(q, v)
			}
		}
	}
	if len(topoNodes) < len(activeIDs) {
		topoNodes = activeIDs
	}

	remap := make(map[int]int, len(topoNodes))
	maxLayer := 0
	byLayer := make(map[int][]int)
	for idx, oldID := range topoNodes {
		newNum := idx + 1
		remap[oldID] = newNum
		l := layerOf[oldID]
		if l > maxLayer {
			maxLayer = l
		}
		byLayer[l] = append(byLayer[l], newNum)
	}

	for i := range edges {
		edges[i].From = remap[edges[i].From]
		edges[i].To = remap[edges[i].To]
	}

	maxRowsInLayer := 1
	for _, list := range byLayer {
		if len(list) > maxRowsInLayer {
			maxRowsInLayer = len(list)
		}
	}

	colSpacing := 200.0
	if maxLayer > 6 {
		colSpacing = 175.0
	}
	rowSpacing := 112.0
	padX := 88.0
	padY := 92.0
	width := math.Max(1120.0, padX*2+float64(maxLayer)*colSpacing)
	height := math.Max(420.0, padY*2+float64(maxRowsInLayer-1)*rowSpacing+80.0)

	nodes := make([]AOANode, 0, len(topoNodes))
	nodePos := make(map[int]AOANode, len(topoNodes))
	for _, oldID := range topoNodes {
		num := remap[oldID]
		l := layerOf[oldID]
		peers := byLayer[l]
		rowIdx := 0
		for idx, p := range peers {
			if p == num {
				rowIdx = idx
				break
			}
		}
		yCenter := height / 2.0
		totalSpan := float64(len(peers)-1) * rowSpacing
		y := yCenter - totalSpan/2.0 + float64(rowIdx)*rowSpacing
		x := padX + float64(l)*colSpacing
		node := AOANode{
			ID:    num,
			Label: fmt.Sprintf("%d", num),
			ET:    endTimeByNode[oldID],
			LT:    lateTimeByNode[oldID],
			X:     x,
			Y:     y,
		}
		nodes = append(nodes, node)
		nodePos[num] = node
	}

	return AOAGraph{
		Nodes:  nodes,
		Edges:  edges,
		Width:  width,
		Height: height,
	}
}
