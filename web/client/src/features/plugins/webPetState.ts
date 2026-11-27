import { useSyncExternalStore } from 'react';
import {
  loadWebPetSettings,
  onWebEventReconnect,
  subscribeWebPetSettings,
  updateWebPetSettings,
  type WebPetChange,
  type WebPetSettings,
} from '../../shared/bridge/web';

export const WEB_PET_ID = 'openbidkit-pet';
export const WEB_PET_OPEN_EVENT = 'yibiao:web-pet-open';

type WebPetState = WebPetSettings & { ready: boolean; error: string };

const initialState: WebPetState = { installed: false, enabled: false, placement: 'right', ready: false, error: '' };
let state = initialState;
let reading: AbortController | undefined;
let stopWatching: (() => void) | undefined;
const listeners = new Set<() => void>();

function publish(next: WebPetState) {
  state = next;
  listeners.forEach((listener) => listener());
}

export async function refreshWebPet() {
  reading?.abort();
  const attempt = new AbortController();
  reading = attempt;
  try {
    const settings = await loadWebPetSettings(attempt.signal);
    if (!attempt.signal.aborted) publish({ ...settings, ready: true, error: '' });
  } catch (error) {
    if (!attempt.signal.aborted) {
      publish({ ...state, error: error instanceof Error ? error.message : '无法读取桌宠设置' });
    }
  } finally {
    if (reading === attempt) reading = undefined;
  }
}

function subscribe(listener: () => void) {
  if (window.yibiao?.platform !== 'web') return () => undefined;
  listeners.add(listener);
  if (listeners.size === 1) {
    const refresh = () => { void refreshWebPet(); };
    const unsubscribe = subscribeWebPetSettings(refresh);
    const unsubscribeReconnect = onWebEventReconnect(refresh);
    window.addEventListener('focus', refresh);
    stopWatching = () => {
      window.removeEventListener('focus', refresh);
      unsubscribeReconnect();
      unsubscribe();
      reading?.abort();
      state = initialState;
    };
    refresh();
  }
  return () => {
    listeners.delete(listener);
    if (!listeners.size) {
      stopWatching?.();
      stopWatching = undefined;
    }
  };
}

function getSnapshot() {
  return state;
}

export function useWebPetState() {
  return useSyncExternalStore(subscribe, getSnapshot);
}

export function useWebPetEnabled() {
  return useWebPetState().enabled;
}

export async function changeWebPet(change: WebPetChange) {
  const settings = await updateWebPetSettings(change);
  if (!listeners.size) return;
  publish({ ...settings, ready: true, error: '' });
  window.dispatchEvent(new Event('yibiao:plugins-changed'));
  void refreshWebPet();
}

export function openWebPet() {
  window.dispatchEvent(new Event(WEB_PET_OPEN_EVENT));
}
