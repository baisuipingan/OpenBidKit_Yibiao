import { forwardRef, type InputHTMLAttributes } from 'react';

export interface AppInputProps extends Omit<InputHTMLAttributes<HTMLInputElement>, 'size'> {
  size?: 'sm' | 'md' | 'lg';
  invalid?: boolean;
}

/** 统一单行输入框：对齐 MiloBid 清透现代蓝灰设计规范 */
const AppInput = forwardRef<HTMLInputElement, AppInputProps>(function AppInput(
  { size = 'md', invalid = false, className = '', ...props },
  ref,
) {
  const classes = [
    'yb-input',
    size !== 'md' ? `is-${size}` : '',
    invalid ? 'is-invalid' : '',
    className,
  ]
    .filter(Boolean)
    .join(' ');

  return <input ref={ref} aria-invalid={invalid || undefined} className={classes} {...props} />;
});

export default AppInput;
