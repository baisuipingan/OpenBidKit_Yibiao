import * as Popover from '@radix-ui/react-popover';
import { CheckIcon, ChevronDownIcon } from '@radix-ui/react-icons';
import {
  Children,
  Fragment,
  isValidElement,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactElement,
  type ReactNode,
} from 'react';

export interface AppSelectOption {
  value: string;
  label: string;
  description?: string;
  disabled?: boolean;
}

export interface AppSelectOptionGroup {
  label: string;
  options: AppSelectOption[];
}

export type AppSelectOptionItem = AppSelectOption | AppSelectOptionGroup;

export interface AppSelectProps {
  value: string | number;
  onValueChange: (value: string) => void;
  /** 推荐方式：结构化选项列表（支持分组与副标题描述） */
  options?: AppSelectOptionItem[];
  /** 兼容方式：支持直接传入 <option> / <optgroup> 子节点 */
  children?: ReactNode;
  placeholder?: string;
  disabled?: boolean;
  size?: 'sm' | 'md' | 'lg';
  variant?: 'default' | 'surface' | 'accent';
  invalid?: boolean;
  searchable?: boolean;
  searchPlaceholder?: string;
  emptyText?: string;
  align?: 'start' | 'center' | 'end';
  id?: string;
  name?: string;
  className?: string;
  contentClassName?: string;
  title?: string;
  'aria-label'?: string;
  'aria-labelledby'?: string;
}

function isOptionGroup(item: AppSelectOptionItem): item is AppSelectOptionGroup {
  return 'options' in item && Array.isArray(item.options);
}

function extractText(node: ReactNode): string {
  if (node == null || typeof node === 'boolean') return '';
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(extractText).join('');
  if (isValidElement<{ children?: ReactNode }>(node)) {
    return extractText(node.props.children);
  }
  return '';
}

function parseChildrenToItems(children: ReactNode): AppSelectOptionItem[] {
  const result: AppSelectOptionItem[] = [];
  Children.forEach(children, (child) => {
    if (!isValidElement(child)) return;
    if (child.type === Fragment) {
      const frag = child as ReactElement<{ children?: ReactNode }>;
      result.push(...parseChildrenToItems(frag.props.children));
      return;
    }
    if (child.type === 'optgroup') {
      const groupEl = child as ReactElement<{ label?: string; disabled?: boolean; children?: ReactNode }>;
      const groupDisabled = Boolean(groupEl.props.disabled);
      const groupOpts: AppSelectOption[] = [];
      Children.forEach(groupEl.props.children, (optChild) => {
        if (!isValidElement(optChild) || optChild.type !== 'option') return;
        const optEl = optChild as ReactElement<{ value?: string | number; disabled?: boolean; children?: ReactNode }>;
        const label = extractText(optEl.props.children).trim();
        const val = optEl.props.value !== undefined ? String(optEl.props.value) : label;
        groupOpts.push({
          value: val,
          label: label || val,
          disabled: groupDisabled || Boolean(optEl.props.disabled),
        });
      });
      result.push({
        label: groupEl.props.label || '',
        options: groupOpts,
      });
      return;
    }
    if (child.type === 'option') {
      const optEl = child as ReactElement<{ value?: string | number; disabled?: boolean; children?: ReactNode }>;
      const label = extractText(optEl.props.children).trim();
      const val = optEl.props.value !== undefined ? String(optEl.props.value) : label;
      result.push({
        value: val,
        label: label || val,
        disabled: Boolean(optEl.props.disabled),
      });
    }
  });
  return result;
}

/**
 * 统一自定义下拉选择器：基于 Radix Popover 实现，替代所有浏览器原生 <select>。
 * 解决 Windows/macOS 原生下拉弹窗样式突兀、圆角/阴影/配色割裂的问题，
 * 并统一支持键盘上下导航、分组、搜索、弹窗内防裁剪与无障碍属性。
 */
export default function AppSelect({
  value,
  onValueChange,
  options,
  children,
  placeholder = '请选择',
  disabled = false,
  size = 'md',
  variant = 'default',
  invalid = false,
  searchable = false,
  searchPlaceholder = '搜索选项...',
  emptyText = '暂无匹配选项',
  align = 'start',
  id,
  name,
  className = '',
  contentClassName = '',
  title,
  'aria-label': ariaLabel,
  'aria-labelledby': ariaLabelledBy,
}: AppSelectProps) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [highlightedIndex, setHighlightedIndex] = useState(-1);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const viewportRef = useRef<HTMLDivElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);

  const stringValue = value == null ? '' : String(value);

  const normalizedItems = useMemo<AppSelectOptionItem[]>(() => {
    if (options) return options;
    return parseChildrenToItems(children);
  }, [options, children]);

  const flatOptions = useMemo<AppSelectOption[]>(() => {
    const list: AppSelectOption[] = [];
    for (const item of normalizedItems) {
      if (isOptionGroup(item)) {
        list.push(...item.options);
      } else {
        list.push(item);
      }
    }
    return list;
  }, [normalizedItems]);

  const filteredItems = useMemo<AppSelectOptionItem[]>(() => {
    const keyword = query.trim().toLowerCase();
    if (!keyword) return normalizedItems;
    const match = (opt: AppSelectOption) =>
      opt.label.toLowerCase().includes(keyword) ||
      (opt.description ? opt.description.toLowerCase().includes(keyword) : false);
    const out: AppSelectOptionItem[] = [];
    for (const item of normalizedItems) {
      if (isOptionGroup(item)) {
        const matched = item.options.filter(match);
        if (matched.length > 0) out.push({ label: item.label, options: matched });
      } else if (match(item)) {
        out.push(item);
      }
    }
    return out;
  }, [normalizedItems, query]);

  const visibleFlatOptions = useMemo<AppSelectOption[]>(() => {
    const list: AppSelectOption[] = [];
    for (const item of filteredItems) {
      if (isOptionGroup(item)) {
        list.push(...item.options);
      } else {
        list.push(item);
      }
    }
    return list;
  }, [filteredItems]);

  const selectedOption = useMemo(
    () => flatOptions.find((opt) => opt.value === stringValue),
    [flatOptions, stringValue],
  );

  useEffect(() => {
    if (!open) {
      setQuery('');
      setHighlightedIndex(-1);
      return;
    }
    const idx = visibleFlatOptions.findIndex((opt) => opt.value === stringValue && !opt.disabled);
    const fallback = idx >= 0 ? idx : visibleFlatOptions.findIndex((opt) => !opt.disabled);
    setHighlightedIndex(fallback);
    if (searchable) {
      window.requestAnimationFrame(() => searchInputRef.current?.focus());
    }
    window.requestAnimationFrame(() => {
      const selectedEl = viewportRef.current?.querySelector<HTMLElement>('[data-selected="true"]');
      selectedEl?.scrollIntoView({ block: 'nearest' });
    });
  }, [open]);

  useEffect(() => {
    if (!open) return;
    if (highlightedIndex >= 0 && highlightedIndex < visibleFlatOptions.length) {
      const target = viewportRef.current?.querySelector<HTMLElement>(`[data-option-index="${highlightedIndex}"]`);
      target?.scrollIntoView({ block: 'nearest' });
    }
  }, [highlightedIndex, open, visibleFlatOptions.length]);

  const moveHighlight = (delta: 1 | -1) => {
    const count = visibleFlatOptions.length;
    if (count === 0) return;
    let cursor = highlightedIndex;
    for (let step = 0; step < count; step += 1) {
      cursor = (cursor + delta + count) % count;
      if (!visibleFlatOptions[cursor]?.disabled) {
        setHighlightedIndex(cursor);
        return;
      }
    }
  };

  const handleSelectOption = (opt: AppSelectOption) => {
    if (opt.disabled) return;
    if (opt.value !== stringValue) {
      onValueChange(opt.value);
    }
    setOpen(false);
    window.requestAnimationFrame(() => triggerRef.current?.focus());
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    if (disabled) return;
    if (!open) {
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp' || event.key === 'Enter' || event.key === ' ') {
        event.preventDefault();
        setOpen(true);
      }
      return;
    }
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      moveHighlight(1);
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      moveHighlight(-1);
    } else if (event.key === 'Home') {
      event.preventDefault();
      const first = visibleFlatOptions.findIndex((o) => !o.disabled);
      if (first >= 0) setHighlightedIndex(first);
    } else if (event.key === 'End') {
      event.preventDefault();
      for (let i = visibleFlatOptions.length - 1; i >= 0; i -= 1) {
        if (!visibleFlatOptions[i]?.disabled) {
          setHighlightedIndex(i);
          break;
        }
      }
    } else if (event.key === 'Enter' || (event.key === ' ' && !searchable)) {
      event.preventDefault();
      const current = visibleFlatOptions[highlightedIndex];
      if (current && !current.disabled) {
        handleSelectOption(current);
      }
    } else if (event.key === 'Escape') {
      event.preventDefault();
      setOpen(false);
      triggerRef.current?.focus();
    }
  };

  const triggerClasses = [
    'yb-select-trigger',
    size !== 'md' ? `is-${size}` : '',
    variant !== 'default' ? `is-${variant}` : '',
    invalid ? 'is-invalid' : '',
    className,
  ]
    .filter(Boolean)
    .join(' ');

  const displayLabel = selectedOption ? selectedOption.label : placeholder;
  const isPlaceholder = !selectedOption || (selectedOption.value === '' && !stringValue);

  let optionCounter = 0;
  const renderOption = (opt: AppSelectOption) => {
    const idx = optionCounter;
    optionCounter += 1;
    const isSelected = opt.value === stringValue;
    const isHighlighted = idx === highlightedIndex;
    return (
      <button
        key={`${opt.value}-${idx}`}
        type="button"
        role="option"
        aria-selected={isSelected}
        data-selected={isSelected ? 'true' : undefined}
        data-option-index={idx}
        disabled={opt.disabled}
        className={`yb-select-option${isSelected ? ' is-selected' : ''}${isHighlighted ? ' is-highlighted' : ''}`}
        onMouseEnter={() => {
          if (!opt.disabled) setHighlightedIndex(idx);
        }}
        onClick={(event) => {
          event.preventDefault();
          event.stopPropagation();
          handleSelectOption(opt);
        }}
      >
        <span className="yb-select-option-copy">
          <span className="yb-select-option-label">{opt.label}</span>
          {opt.description ? <span className="yb-select-option-desc">{opt.description}</span> : null}
        </span>
        {isSelected ? <CheckIcon className="yb-select-option-check" aria-hidden="true" /> : null}
      </button>
    );
  };

  return (
    <Popover.Root open={disabled ? false : open} onOpenChange={(next) => !disabled && setOpen(next)}>
      {name ? <input type="hidden" name={name} value={stringValue} /> : null}
      <Popover.Trigger asChild>
        <button
          ref={triggerRef}
          id={id}
          type="button"
          role="combobox"
          aria-expanded={open}
          aria-haspopup="listbox"
          aria-label={ariaLabel}
          aria-labelledby={ariaLabelledBy}
          aria-invalid={invalid || undefined}
          title={title ?? selectedOption?.label}
          disabled={disabled}
          className={triggerClasses}
          onKeyDown={handleKeyDown}
        >
          <span className={`yb-select-value${isPlaceholder ? ' is-placeholder' : ''}`}>
            {displayLabel}
          </span>
          <ChevronDownIcon className="yb-select-chevron" aria-hidden="true" />
        </button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          align={align}
          sideOffset={6}
          collisionPadding={12}
          className={`yb-select-content${contentClassName ? ` ${contentClassName}` : ''}`}
          onKeyDown={handleKeyDown}
          onOpenAutoFocus={(event) => {
            if (!searchable) {
              event.preventDefault();
            }
          }}
          onPointerDownOutside={(event) => {
            // 若组件被 <label> 包裹，点击同属 <label> 区域时避免先关闭再由原生 label 转发点击重新打开
            const target = event.target as Node | null;
            const wrappingLabel = triggerRef.current?.closest('label');
            if (wrappingLabel && target && wrappingLabel.contains(target) && !triggerRef.current?.contains(target)) {
              event.preventDefault();
            }
          }}
        >
          {searchable ? (
            <div className="yb-select-search-wrap">
              <input
                ref={searchInputRef}
                type="text"
                className="yb-select-search-input"
                value={query}
                placeholder={searchPlaceholder}
                onChange={(event) => {
                  setQuery(event.target.value);
                  setHighlightedIndex(0);
                }}
              />
            </div>
          ) : null}
          <div
            ref={viewportRef}
            role="listbox"
            className="yb-select-viewport"
            onWheel={(event) => event.stopPropagation()}
          >
            {visibleFlatOptions.length === 0 ? (
              <div className="yb-select-empty">{emptyText}</div>
            ) : (
              filteredItems.map((item, groupIdx) =>
                isOptionGroup(item) ? (
                  <div className="yb-select-group" key={`group-${item.label}-${groupIdx}`} role="group" aria-label={item.label}>
                    {item.label ? <div className="yb-select-group-label">{item.label}</div> : null}
                    {item.options.map(renderOption)}
                  </div>
                ) : (
                  renderOption(item)
                ),
              )
            )}
          </div>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}
