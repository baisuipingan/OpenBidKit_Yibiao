/// <reference types="vite/client" />

import type { MiloBidBridge } from './shared/types';

declare global {
  interface Window {
    milobid: MiloBidBridge;
    milobidClient?: {
      appName: string;
      platform: string;
    };
  }
}

export {};
