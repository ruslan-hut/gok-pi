import { HttpClient, HttpErrorResponse, HttpInterceptorFn } from '@angular/common/http';
import { Injectable, computed, inject, signal } from '@angular/core';
import { firstValueFrom, tap } from 'rxjs';

const TOKEN_KEY = 'gok-pi-auth-token';
const EXPIRY_KEY = 'gok-pi-auth-expires';

export type Role = 'admin' | 'operator';

/** AuthUser is who the session belongs to, from /api/auth/me. */
export interface AuthUser {
  username: string;
  name?: string;
  role: Role;
  /** wattbrews (evsys-back account) or local (fallback sign-in). */
  source: 'wattbrews' | 'local';
  expires_at?: string;
}

/** AuthMethods says which ways to sign in the server offers. */
export interface AuthMethods {
  wattbrews: boolean;
  local: boolean;
}

interface LoginResponse {
  token: string;
  expires_at: string;
}

function readToken(): string | null {
  const token = localStorage.getItem(TOKEN_KEY);
  if (token === null) return null;
  const expiry = localStorage.getItem(EXPIRY_KEY);
  if (expiry && Date.now() > new Date(expiry).getTime()) {
    localStorage.removeItem(TOKEN_KEY);
    localStorage.removeItem(EXPIRY_KEY);
    return null;
  }
  return token;
}

/**
 * Auth holds the UI session. There is no public mode: without a session the
 * app shows the sign-in page only. An admin may change anything; an operator
 * sees everything and changes nothing. See doc/access.md.
 */
@Injectable({ providedIn: 'root' })
export class Auth {
  private readonly http = inject(HttpClient);
  private readonly tokenValue = signal<string | null>(readToken());
  private readonly userValue = signal<AuthUser | null>(null);

  readonly token = this.tokenValue.asReadonly();
  readonly user = this.userValue.asReadonly();
  readonly loggedIn = computed(() => this.userValue() !== null);
  readonly isAdmin = computed(() => this.userValue()?.role === 'admin');
  /** readonly: the session may look but not change anything (operator). */
  readonly readonly = computed(() => !this.isAdmin());
  /** unreachable: the last check could not reach the server, so the stored session is unconfirmed. */
  readonly unreachable = signal(false);

  private expiryTimer: ReturnType<typeof setTimeout> | undefined;

  /** currentToken re-checks expiry, for callers outside the signal graph. */
  currentToken(): string | null {
    const t = readToken();
    if (t !== this.tokenValue()) {
      this.tokenValue.set(t);
      if (t === null) this.userValue.set(null);
    }
    return t;
  }

  /**
   * init asks the server who this session is. A server without sign-in
   * configured answers for a visitor with no token too.
   */
  async init(): Promise<void> {
    try {
      const me = await firstValueFrom(this.http.get<AuthUser>('/api/auth/me'));
      this.unreachable.set(false);
      this.setUser(me);
    } catch (err) {
      // Only a refusal ends the session; an unreachable server leaves it to a retry.
      if (err instanceof HttpErrorResponse && err.status === 401) {
        this.unreachable.set(false);
        this.clear();
      } else {
        this.unreachable.set(true);
      }
    }
  }

  methods(): Promise<AuthMethods> {
    return firstValueFrom(this.http.get<AuthMethods>('/api/auth/methods'));
  }

  /** wattbrewsUrl starts the sign-in with a Wattbrews account; a full page load. */
  wattbrewsUrl(returnUrl: string): string {
    return `/api/auth/login?return=${encodeURIComponent(returnUrl)}`;
  }

  /** completeSignIn takes the session token the Wattbrews callback handed over. */
  async completeSignIn(token: string): Promise<void> {
    this.store(token);
    await this.init();
    if (!this.loggedIn()) {
      this.clear();
      throw new Error('auth.failed');
    }
  }

  /** loginLocal is the fallback sign-in with the username and password from the server config. */
  async loginLocal(username: string, password: string): Promise<void> {
    let res: LoginResponse;
    try {
      res = await firstValueFrom(this.http.post<LoginResponse>('/api/login', { username, password }));
    } catch (err) {
      const status = (err as { status?: number }).status;
      throw new Error(status === 401 ? 'auth.invalid' : 'auth.failed');
    }
    this.store(res.token);
    await this.init();
    if (!this.loggedIn()) {
      this.clear();
      throw new Error('auth.failed');
    }
  }

  /** logout ends the session on the server too, which revokes the Wattbrews grant. */
  logout(): void {
    const token = this.tokenValue();
    this.clear();
    if (token) {
      // Sent with the old token explicitly: the session is already gone locally.
      this.http
        .post('/api/auth/logout', null, { headers: { 'X-Auth-Token': token } })
        .subscribe({ error: () => undefined });
    }
  }

  /** clear forgets the session locally, after the server stopped accepting it. */
  clear(): void {
    clearTimeout(this.expiryTimer);
    localStorage.removeItem(TOKEN_KEY);
    localStorage.removeItem(EXPIRY_KEY);
    this.tokenValue.set(null);
    this.userValue.set(null);
  }

  private store(token: string): void {
    localStorage.setItem(TOKEN_KEY, token);
    localStorage.removeItem(EXPIRY_KEY);
    this.tokenValue.set(token);
  }

  private setUser(me: AuthUser): void {
    if (me.expires_at) localStorage.setItem(EXPIRY_KEY, me.expires_at);
    this.userValue.set(me);
    this.armExpiry();
  }

  /** armExpiry drops the session when it expires, before a poll would get a 401 for it. */
  private armExpiry(): void {
    clearTimeout(this.expiryTimer);
    const expiry = localStorage.getItem(EXPIRY_KEY);
    if (!expiry) return;
    // setTimeout overflows past ~24.8 days; re-arm in steps.
    const ms = Math.min(new Date(expiry).getTime() - Date.now(), 2 ** 31 - 1);
    this.expiryTimer = setTimeout(() => {
      if (this.currentToken() === null) this.clear();
      else this.armExpiry();
    }, Math.max(ms, 0));
  }
}

/**
 * authInterceptor adds X-Auth-Token to API calls when a session exists. A 401
 * means the server no longer knows the session (it restarted, the token
 * expired, or evsys-back took the access away), so the UI forgets it and the
 * route guards send the user to the sign-in page.
 */
export const authInterceptor: HttpInterceptorFn = (req, next) => {
  const auth = inject(Auth);
  const token = auth.currentToken();
  if (!req.url.startsWith('/api/') || req.url === '/api/login') return next(req);
  const sent = token ? req.clone({ setHeaders: { 'X-Auth-Token': token } }) : req;
  return next(sent).pipe(
    tap({
      error: (err: unknown) => {
        if (err instanceof HttpErrorResponse && err.status === 401 && token && auth.token() === token) {
          auth.clear();
        }
      },
    }),
  );
};
