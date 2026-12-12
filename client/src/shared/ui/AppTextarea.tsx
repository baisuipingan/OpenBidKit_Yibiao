import { forwardRef, type TextareaHTMLAttributes } from 'react';

export interface AppTextareaProps extends TextareaHTMLAttributes<HTMLTextAreaElement> {
  size?: 'sm' | 'md';
  invalid?: boolean;
}

/** 统一多行文本框：对齐 MiloBid 清透现代蓝灰设计规范 */
const AppTextarea = forwardRef<HTMLTextAreaElement, AppTextareaProps>(function AppTextarea(
  { size = 'md', invalid = false, className = '', ...props },
  ref,
) {
  const classes = [
    'yb-textarea',
    size !== 'md' ? `is-${size}` : '',
    invalid ? 'is-invalid' : '',
    className,
  ]
    .filter(Boolean)
    .join(' ');

  return <textarea ref={ref} aria-invalid={invalid || undefined} className={classes} {...props} />;
});

export default AppTextarea;
