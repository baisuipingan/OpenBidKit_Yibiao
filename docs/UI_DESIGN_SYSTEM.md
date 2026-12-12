# MiloBid UI 设计规范与组件使用指南

本文档定义 `client/` 的统一视觉体系、表单控件规范与共享组件清单。**凡新增页面、弹窗、配置项或调整交互组件，必须严格遵循本文档，不得手写原生 `<select>` 或未经规范化的裸表单控件。**

---

## 1. 视觉体系（清透现代蓝灰 · Linear / Stripe SaaS 风）

所有设计变量定义在 [`client/src/styles/tokens.css`](../client/src/styles/tokens.css)，**禁止在页面样式中硬编码散落色值**（如旧版 `#eef3fa`、`#ccd6e3`、`#CBD5E1`）。

### 1.1 色彩 Tokens

| 角色 | CSS 变量 | 色值 | 用途 |
| --- | --- | --- | --- |
| 主品牌色 | `--yb-primary` / `--yb-primary-hover` | `#4F46E5` / `#4338CA` | 主按钮、聚焦描边、选中态 |
| 主色浅底 | `--yb-primary-soft` | `#EEF2FF` | 选中项底纹、导航激活、强调型选择器 |
| 页面画布 | `--yb-bg` | `#F6F8FB` | 应用主背景画布 |
| 卡片表面 | `--yb-surface` | `#FFFFFF` | 卡片、弹窗、下拉菜单面板 |
| 浅灰表面 | `--yb-surface-subtle` | `#F8FAFD` | 悬浮高亮、次级分区底色 |
| 边框阶梯 | `--yb-border-soft` / `--yb-border` / `--yb-border-strong` | `#EEF2F7` / `#E5EAF2` / `#D0D9E8` | 分割线、卡片边界、强调边界 |
| 文字阶梯 | `--yb-text` / `--yb-text-soft` / `--yb-text-muted` | `#0F172A` / `#475569` / `#8B9BB2` | 主标题与正文、次级说明、辅助提示 |
| 语义色 | `--yb-success` / `--yb-warning` / `--yb-danger` | `#059669` / `#D97706` / `#DC2626` | 成功、警告、危险及对应 `-soft` / `-border` |

### 1.2 圆角与层级（Z-Index）

| 规范项 | CSS 变量 | 数值 | 适用范围 |
| --- | --- | --- | --- |
| 紧凑控件圆角 | `--yb-control-radius-sm` | `8px` | `sm` 尺寸输入框、表内下拉、小徽章 |
| 标准控件圆角 | `--yb-control-radius` | `10px` | `md`/`lg` 输入框、下拉框、多行文本 |
| 卡片/弹窗圆角 | `--yb-radius-lg` / `--yb-radius-xl` | `14px` / `18px` | 信息卡片、主区块、对话框 |
| 胶囊圆角 | `--yb-radius-pill` | `999px` | 主/次按钮、悬浮工具栏、状态标签 |
| 弹窗层 | `.app-dialog-modal` / `.app-dialog-card` | `100` / `101` | 业务对话框 |
| 下拉浮层 | `--yb-z-popover` | `2200` | `AppSelect` 与 Popover 浮层（始终高于弹窗） |
| 全局 Toast | `--yb-z-toast` | `2147483647` | 全局消息提示 |

---

## 2. 表单控件强制规范

所有输入、下拉与多行文本统一复用以下 Tokens（`tokens.css`）：

- **尺寸档位**：
  - `sm`（紧凑/表格/顶栏）：`min-height: 30px`（`--yb-control-height-sm`），圆角 `8px`，字号 `12.5px`
  - `md`（默认标准表单）：`min-height: 36px`（`--yb-control-height-md`），圆角 `10px`，字号 `13px`
  - `lg`（登录/强调输入）：`min-height: 40px`（`--yb-control-height-lg`），圆角 `10px`，字号 `13.5px`
- **五态规范**：
  - **Default**：底色 `--yb-control-bg`（`#F8FAFC`），边框 `1px solid var(--yb-control-border)`（`#D5DEE9`）
  - **Hover**：底色 `--yb-control-bg-hover`（`#FFFFFF`），边框 `--yb-control-border-hover`（`#B8C7DA`）
  - **Focus / Open**：底色 `--yb-control-bg-focus`（`#FFFFFF`），边框 `--yb-control-border-focus`（`#4F46E5`），光环 `--yb-focus-ring`
  - **Invalid / Error**：边框 `--yb-danger`，浅红底 `#FFFAFA`，光环 `--yb-focus-ring-danger`
  - **Disabled**：底色 `--yb-control-bg-disabled`（`#F1F5F9`），文字 `--yb-text-muted`，`opacity: 0.78`，`cursor: not-allowed`

### 2.1 下拉选择器：禁止原生 `<select>`，统一使用 `AppSelect`

- **红线规则**：项目中**严禁**新增原生 `<select>` 标签。浏览器原生下拉菜单在 Windows/macOS 下外观原始且无法自定义圆角、阴影与选中态。
- 统一从 `shared/ui` 导入 `AppSelect`（基于 `@radix-ui/react-popover` 封装，样式在 `src/styles/shared-form-controls.css`）：
  - 支持结构化 `options`（推荐，支持 `description` 副标题与分组 `AppSelectOptionGroup`）及兼容 `<option>` / `<optgroup>` 子节点。
  - 选项超过 8 条时建议开启 `searchable` 支持即时过滤。
  - 支持 `size="sm" | "md" | "lg"`、`variant="default" | "surface" | "accent"`、`invalid`、`disabled`、`placeholder`。
  - 已内置弹窗内防裁剪、滚轮穿透、`<label>` 包裹防误触发及键盘上下/回车/Esc 导航。

```tsx
import { AppField, AppInput, AppSelect, AppTextarea } from '../../../shared/ui';

<AppField label="当前状态" required>
  <AppSelect
    value={status}
    onValueChange={setStatus}
    aria-label="当前状态"
    options={[
      { value: 'draft', label: '草稿' },
      { value: 'candidate', label: '候选方案' },
      { value: 'final', label: '已定稿' },
    ]}
  />
</AppField>
```

### 2.2 输入框与多行文本

- 独立表单优先使用 `AppInput`、`AppTextarea`、`AppField`；需要右侧操作按钮或密码显隐切换时使用 `InputWithAction`。
- 在已有容器（如 `.settings-row`、`.mb-form-field`、`.credential-form-field`）中使用原生 `<input>` / `<textarea>` 时，依赖 `tokens.css` 零权重 `:where(...)` 基线和容器的统一 Token 样式，**禁止为某个新卡片只写 `width: 100%` 而漏写控件风格或覆盖成裸样式**。
- 禁止使用 `background: ...` 简写去覆盖带背景图标的元素，若需改底色一律使用 `background-color`。

---

## 3. 共享 UI 组件速查表（`client/src/shared/ui/`）

新增功能前先查此表，禁止重复造轮子：

| 组件 | 用途 | 禁止替代写法 |
| --- | --- | --- |
| `AppSelect` | 所有下拉选择器 | 禁止使用原生 `<select>` |
| `AppInput` | 单行文本 / 数字 / 邮箱 / 密码输入 | 禁止手写无样式 `<input>` |
| `AppTextarea` | 多行文本输入 | 禁止手写无样式 `<textarea>` |
| `AppField` | 字段标签 + 必填星号 + 说明/错误提示 | 禁止使用未定义的 `.field` 类 |
| `InputWithAction` | 带密码显隐或右侧按钮的复合输入框 | 禁止自行拼装边框与按钮 |
| `AppSwitch` | 开关控件（基于 Radix Switch） | 禁止用 checkbox 拼装开关 |
| `AppDialog` | 标准弹窗（遮罩 + 标题 + 内容 + 操作区） | 禁止使用 `window.alert` |
| `ToastProvider` (`useToast`) | 成功 / 错误 / 普通轻提示 | 禁止使用 `alert()` |
| `EmptyState` | 空态提示（图标 + 标题 + 引导动作） | 禁止只写一行“暂无数据” |
| `ProgressBar` | 统一进度条 | 禁止各页面手写不同配色进度条 |
| `FloatingToolbar` | 页面底部悬浮操作条 | 禁止自行 `position: fixed` 另造底栏 |
| `OptionCardList` | 卡片式单选引导列表 | 禁止散落写不一致的选项卡片 |

### 3.1 按钮规范

- 主操作：`className="primary-action"`（胶囊渐变主色）
- 次操作：`className="secondary-action"`（白底主色描边）
- 危险操作：`className="danger-action"`（浅红底警示描边）
- 轻量行内按钮：`className="inline-action"` 或 `className="mb-inline-btn"`（危险加 `is-danger`）
- 纯文字按钮：`className="text-button"`

---

## 4. 新增 / 修改 UI 自查清单（Checklist）

提交任何前端改动前，逐项核对：

1. **零原生 `<select>`**：全局搜索改动文件确认没有 `<select` 标签，全部使用 `AppSelect`。
2. **复用共享组件**：弹窗用 `AppDialog`、开关用 `AppSwitch`、提示用 `useToast`、输入框/文本域使用 `AppInput`/`AppTextarea` 或统一 Token 容器。
3. **无硬编码旧色值**：表单边框与底色只引用 `--yb-control-*` 或 `--yb-*` 变量，不写 `#eef3fa`、`#ccd6e3` 等历史散落色值。
4. **尺寸与对齐一致**：同一行或同一表单卡片内的输入框、下拉框和按钮保持同一尺寸档位（`sm` 30px 或 `md` 36px）。
5. **交互态完整**：确认 Hover、Focus、Disabled、空值占位与弹窗内展开不被父级 `overflow: hidden` 裁切。
