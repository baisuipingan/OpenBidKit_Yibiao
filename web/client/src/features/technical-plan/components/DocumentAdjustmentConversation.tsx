import { useLayoutEffect, useRef } from 'react';
import type { DocumentAdjustmentTurn } from '../types';

const statusLabels: Record<DocumentAdjustmentTurn['status'], string> = {
  running: '进行中',
  success: '已完成',
  error: '失败',
  interrupted: '已中断',
};

interface DocumentAdjustmentConversationProps {
  turns: DocumentAdjustmentTurn[];
  activeTaskId?: string;
  retryDisabled: boolean;
  onRetry: () => void;
  onDownload?: () => void;
  onPreview?: () => void;
}

export default function DocumentAdjustmentConversation({
  turns,
  activeTaskId,
  retryDisabled,
  onRetry,
  onDownload,
  onPreview,
}: DocumentAdjustmentConversationProps) {
  const listRef = useRef<HTMLOListElement>(null);
  const followLatest = useRef(true);
  const last = turns.at(-1);

  useLayoutEffect(() => {
    const list = listRef.current;
    if (list && followLatest.current) list.scrollTop = list.scrollHeight;
  }, [last?.taskId, last?.status, last?.reply]);

  if (!last) return null;

  return (
    <ol
      ref={listRef}
      className="document-adjustment-conversation"
      aria-label="调整对话"
      tabIndex={0}
      onScroll={event => {
        const list = event.currentTarget;
        followLatest.current = list.scrollHeight - list.clientHeight - list.scrollTop < 32;
      }}
    >
      {turns.map(turn => {
        const current = turn.taskId === activeTaskId;
        const retryable = current && (turn.status === 'error' || turn.status === 'interrupted');
        return (
          <li key={turn.taskId}>
            <div className="document-adjustment-request">
              <div className="document-adjustment-message-meta">
                <strong>{turn.origin === 'export' ? '导出修复' : turn.retryOfTaskId ? '继续调整' : turn.sectionIds?.length ? '章节调整' : '你'}</strong>
                {turn.timestamp && (
                  <time dateTime={turn.timestamp}>{new Date(turn.timestamp).toLocaleString('zh-CN', { hour12: false })}</time>
                )}
              </div>
              <p>{turn.requirement}</p>
            </div>
            <div className="document-adjustment-reply" role={current ? 'status' : undefined}>
              <div className="document-adjustment-message-meta">
                <strong>AI 调整</strong>
                <span>{statusLabels[turn.status]}</span>
              </div>
              {turn.reply && <p>{turn.reply}</p>}
              {retryable && (
                <button type="button" className="secondary-action" disabled={retryDisabled} onClick={onRetry}>继续上次调整</button>
              )}
              {current && turn.exportVerified && onDownload && (
                <button type="button" className="secondary-action" onClick={onDownload}>下载修复后的 Word</button>
              )}
              {current && turn.exportVerified && onPreview && (
                <button type="button" className="secondary-action" onClick={onPreview}>预览修复后的排版</button>
              )}
            </div>
          </li>
        );
      })}
    </ol>
  );
}
