import { createContext, useContext } from 'react';

export interface WebSessionUser {
  id: string;
  role: string;
  tenantId: string;
}

export const WebSessionContext = createContext<WebSessionUser | null>(null);

export function useCanManageWorkspace(): boolean {
  const user = useContext(WebSessionContext);
  return window.milobid.platform !== 'web' || user?.role === 'owner' || user?.role === 'admin';
}
