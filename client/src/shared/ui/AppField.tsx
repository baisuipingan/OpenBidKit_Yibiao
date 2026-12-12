import type { ReactNode } from 'react';

export interface AppFieldProps {
  label?: ReactNode;
  required?: boolean;
  hint?: ReactNode;
  error?: ReactNode;
  htmlFor?: string;
  className?: string;
  children: ReactNode;
}

/** 统一表单字段容器：标签 + 必填标记 + 控件 + 辅助说明/错误提示 */
export default function AppField({
  label,
  required = false,
  hint,
  error,
  htmlFor,
  className = '',
  children,
}: AppFieldProps) {
  return (
    <div className={`yb-field${className ? ` ${className}` : ''}`}>
      {label ? (
        <label className="yb-field-label" htmlFor={htmlFor}>
          <span>{label}</span>
          {required ? <span className="yb-field-required" aria-hidden="true">*</span> : null}
        </label>
      ) : null}
      {children}
      {error ? (
        <span className="yb-field-error" role="alert">{error}</span>
      ) : hint ? (
        <span className="yb-field-hint">{hint}</span>
      ) : null}
    </div>
  );
}
