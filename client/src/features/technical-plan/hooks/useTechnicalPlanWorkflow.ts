import { useCallback, useEffect, useRef, useState, type SetStateAction } from 'react';
import { getProjectId, loadWebTechnicalPlan, onWebEventReconnect } from '../../../shared/bridge/web';
import { DEFAULT_OUTLINE_WORD_CONTROL_OPTIONS } from '../../../shared/types';
import { technicalPlanStorage } from '../services/technicalPlanStorage';
import type { TechnicalPlanState } from '../types';

const initialState: TechnicalPlanState = {
  step: 'document-analysis',
  tenderFile: null,
  tenderFiles: [],
  bidTemplateExists: false,
  originalPlanFile: null,
  projectOverview: '',
  techRequirements: '',
  bidAnalysisMode: 'key',
  bidAnalysisSelectedTaskIds: [],
  bidAnalysisTasks: {},
  bidAnalysisProgress: 0,
  bidSectionMode: 'single',
  bidSectionAutoEnabled: false,
  bidSectionAutoMode: null,
  bidSections: [],
  bidSectionExtractionStatus: 'idle',
  bidSectionExtractionError: undefined,
  bidFormatMode: 'open',
  modelPresetId: '',
  targetPages: 0,
  outlineMode: 'standalone-technical',
  outlineExpansionMode: 'ai-complement',
  outlineWordControlOptions: { ...DEFAULT_OUTLINE_WORD_CONTROL_OPTIONS },
  outlineWordControlSnapshot: undefined,
  referenceKnowledgeDocumentIds: [],
  bidSectionExtractionTask: undefined,
  bidAnalysisTask: undefined,
  outlineGenerationTask: undefined,
  outlineAdjustmentTask: undefined,
  globalFactsMode: 'fabricate',
  globalFactsTask: undefined,
  globalFactsAdjustmentTask: undefined,
  globalFacts: [],
  contentGenerationTask: undefined,
  exportTemplateId: '',
  exportTemplateScope: 'ai-only',
  contentGenerationSections: {},
  contentGenerationPlans: {},
  contentGenerationRuntime: undefined,
  outlineData: null,
};

export function useTechnicalPlanWorkflow() {
  const [state, setStateValue] = useState<TechnicalPlanState>(initialState);
  const [hydrated, setHydrated] = useState(false);
  const revision = useRef(0);
  const setState = useCallback((update: SetStateAction<TechnicalPlanState>) => {
    revision.current += 1;
    setStateValue(update);
  }, []);

  useEffect(() => {
    let mounted = true;

    const loadCache = async () => {
      // 先从后端取权威状态。
      //
      // 桌面版靠本地 JSON 缓存就够了（同一台机器只有一份数据），
      // 但 Web 版必须读服务端 —— 只读本地缓存会导致：
      // 刷新页面后招标文件"消失"，明明库里已经导入了。
      try {
        const remoteState = await window.milobid?.technicalPlan.loadState();
        if (mounted && remoteState) {
          setState({ ...initialState, ...remoteState });
          setHydrated(true);
          return;
        }
      } catch (error) {
        console.warn('技术方案远端状态读取失败，回退到本地缓存', error);
      }

      // 远端不可用时回退到本地缓存（离线容错）
      try {
        const cachedState = await technicalPlanStorage.load();
        if (mounted && cachedState) {
          setState({ ...initialState, ...cachedState, outlineExpansionMode: cachedState.outlineExpansionMode || 'ai-complement', globalFactsMode: cachedState.globalFactsMode || 'fabricate' });
        }
      } catch (error) {
        console.warn('技术方案缓存读取失败', error);
      } finally {
        if (mounted) {
          setHydrated(true);
        }
      }
    };

    loadCache();

    return () => {
      mounted = false;
    };
  }, [setState]);

  useEffect(() => {
    if (!hydrated || window.milobid?.platform !== 'web') return;
    let pending: AbortController | undefined;
    let retry: number | undefined;
    const cancel = () => {
      pending?.abort();
      window.clearTimeout(retry);
    };
    const refresh = () => {
      cancel();
      const projectId = getProjectId();
      if (!projectId) return;
      const controller = new AbortController();
      pending = controller;
      const requestedRevision = revision.current;
      void loadWebTechnicalPlan<TechnicalPlanState>(projectId, controller.signal).then(snapshot => {
        if (controller.signal.aborted || getProjectId() !== projectId) return;
        // A newer UI change or task event may already be applied. Read again
        // once the updates settle instead of overwriting them with this reply.
        if (revision.current !== requestedRevision) {
          retry = window.setTimeout(refresh, 350);
          return;
        }
        setState({ ...initialState, ...snapshot });
      }).catch(error => {
        if (!controller.signal.aborted) console.warn('重连后读取投标文件状态失败', error);
      });
    };
    const unsubscribe = onWebEventReconnect(refresh);
    return () => {
      unsubscribe();
      cancel();
    };
  }, [hydrated, setState]);

  return {
    hydrated,
    state,
    setState,
  };
}
