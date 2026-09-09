import { useQueryClient } from "@tanstack/react-query";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";

import { request, tokens } from "../api/client";
import type { Organization, Session, User, Workspace } from "../api/types";

/**
 * Session and tenant selection.
 *
 * The active workspace is a client-side *selection*, never a claim: it travels
 * as a header the server re-authorizes on every request against the caller's
 * membership. Changing it in devtools gets a 403, not another tenant's data.
 */

interface AuthContextValue {
  user: User | null;
  organizations: Organization[];
  workspaceId: string | null;
  workspace: Workspace | null;
  organization: Organization | null;
  ready: boolean;
  signIn: (email: string, password: string) => Promise<void>;
  register: (input: {
    email: string;
    password: string;
    display_name: string;
    organization_name: string;
  }) => Promise<void>;
  signOut: () => Promise<void>;
  selectWorkspace: (id: string) => void;
  refreshTenancy: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const queryClient = useQueryClient();
  const [user, setUser] = useState<User | null>(null);
  const [organizations, setOrganizations] = useState<Organization[]>([]);
  const [workspaceId, setWorkspaceId] = useState<string | null>(tokens.workspaceId);
  const [ready, setReady] = useState(false);

  const loadTenancy = useCallback(async () => {
    const { organizations: orgs } = await request<{ organizations: Organization[] }>(
      "/organizations",
      { workspace: false },
    );
    setOrganizations(orgs);

    // Keep the stored selection when it is still a workspace the user can
    // reach; otherwise fall back to the first available one.
    const available = orgs.flatMap((o) => o.workspaces.map((w) => w.id));
    const stored = tokens.workspaceId;
    const next = stored && available.includes(stored) ? stored : (available[0] ?? null);
    tokens.setWorkspace(next);
    setWorkspaceId(next);
    return orgs;
  }, []);

  // Restore a session on load. A stored refresh token is enough: the API
  // client exchanges it for an access token on the first 401.
  useEffect(() => {
    let cancelled = false;
    void (async () => {
      if (!tokens.refreshToken) {
        setReady(true);
        return;
      }
      try {
        const me = await request<User>("/me", { workspace: false });
        if (cancelled) return;
        setUser(me);
        await loadTenancy();
      } catch {
        tokens.clear();
      } finally {
        if (!cancelled) setReady(true);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [loadTenancy]);

  // A token cleared anywhere in the app (an unrecoverable 401, a logout in
  // another tab) drops the session here too, so the router redirects.
  useEffect(() => {
    const unsubscribe = tokens.subscribe((authenticated) => {
      if (!authenticated) {
        setUser(null);
        setOrganizations([]);
        queryClient.clear();
      }
    });
    return unsubscribe;
  }, [queryClient]);

  const signIn = useCallback(
    async (email: string, password: string) => {
      const session = await request<Session>("/auth/login", {
        method: "POST",
        workspace: false,
        body: { email, password },
      });
      tokens.setSession(session);
      setUser(session.user);
      await loadTenancy();
    },
    [loadTenancy],
  );

  const register = useCallback(
    async (input: {
      email: string;
      password: string;
      display_name: string;
      organization_name: string;
    }) => {
      const session = await request<Session>("/auth/register", {
        method: "POST",
        workspace: false,
        body: input,
      });
      tokens.setSession(session);
      setUser(session.user);
      await loadTenancy();
    },
    [loadTenancy],
  );

  const signOut = useCallback(async () => {
    const refresh = tokens.refreshToken;
    try {
      if (refresh) {
        await request<void>("/auth/logout", {
          method: "POST",
          workspace: false,
          body: { refresh_token: refresh },
        });
      }
    } catch {
      // A failed revocation still ends the local session; the token expires
      // server-side regardless.
    } finally {
      tokens.clear();
      setUser(null);
      setOrganizations([]);
      queryClient.clear();
    }
  }, [queryClient]);

  const selectWorkspace = useCallback(
    (id: string) => {
      tokens.setWorkspace(id);
      setWorkspaceId(id);
      // Every cached query is keyed by workspace, but clearing removes the
      // previous tenant's data from memory rather than leaving it addressable.
      queryClient.clear();
    },
    [queryClient],
  );

  const value = useMemo<AuthContextValue>(() => {
    const organization =
      organizations.find((o) => o.workspaces.some((w) => w.id === workspaceId)) ?? null;
    const found = organization?.workspaces.find((w) => w.id === workspaceId) ?? null;
    const workspace: Workspace | null =
      found && organization
        ? {
            id: found.id,
            slug: found.slug,
            name: found.name,
            organization_id: organization.id,
            role: organization.role,
            settings: (found as unknown as Workspace).settings ?? {
              allow_external_research: false,
              require_approval_for_external: true,
            },
          }
        : null;

    return {
      user,
      organizations,
      workspaceId,
      workspace,
      organization,
      ready,
      signIn,
      register,
      signOut,
      selectWorkspace,
      refreshTenancy: async () => {
        await loadTenancy();
      },
    };
  }, [
    user,
    organizations,
    workspaceId,
    ready,
    signIn,
    register,
    signOut,
    selectWorkspace,
    loadTenancy,
  ]);

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const context = useContext(AuthContext);
  if (!context) throw new Error("useAuth must be used inside AuthProvider");
  return context;
}
