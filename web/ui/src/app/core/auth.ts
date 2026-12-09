import { HttpClient, HttpInterceptorFn } from '@angular/common/http';
import { Injectable, computed, inject, signal } from '@angular/core';
import { firstValueFrom, tap } from 'rxjs';

const TOKEN_KEY = 'gok-pi-auth-token';
const EXPIRY_KEY = 'gok-pi-auth-expires';

interface LoginResponse {
  token: string;
  expires_at: string;
}

function readToken(): string | null {
  // An empty stored token is a session on a server with auth unconfigured.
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
 * Auth holds the UI session. Without a token the dashboard runs in the public
 * read-only mode: overview, telemetry and prices, no commands or edits.
 */
@Injectable({ providedIn: 'root' })
export class Auth {
  private readonly http = inject(HttpClient);
  private readonly tokenValue = signal<string | null>(readToken());

  readonly token = this.tokenValue.asReadonly();
  readonly loggedIn = computed(() => this.tokenValue() !== null);
  readonly readonly = computed(() => !this.loggedIn());

  /** currentToken re-checks expiry, for callers outside the signal graph. */
  currentToken(): string | null {
    const t = readToken();
    if (t !== this.tokenValue()) this.tokenValue.set(t);
    return t;
  }

  async login(username: string, password: string): Promise<void> {
    let res: LoginResponse;
    try {
      res = await firstValueFrom(
        this.http.post<LoginResponse>('/api/login', { username, password }),
      );
    } catch (err) {
      const status = (err as { status?: number }).status;
      throw new Error(status === 401 ? 'auth.invalid' : 'auth.failed');
    }
    // An empty token means the server has no auth configured: full access.
    localStorage.setItem(TOKEN_KEY, res.token ?? '');
    if (res.expires_at) localStorage.setItem(EXPIRY_KEY, res.expires_at);
    this.tokenValue.set(res.token ?? '');
  }

  logout(): void {
    localStorage.removeItem(TOKEN_KEY);
    localStorage.removeItem(EXPIRY_KEY);
    this.tokenValue.set(null);
  }
}

/**
 * authInterceptor adds X-Auth-Token to API calls when a session exists. A 401
 * on a call that carried a token means the server no longer knows the session
 * (it restarted or the token expired), so the UI drops to the read-only mode
 * instead of looking signed in while every write fails.
 */
export const authInterceptor: HttpInterceptorFn = (req, next) => {
  const auth = inject(Auth);
  const token = auth.currentToken();
  if (!token || !req.url.startsWith('/api/') || req.url === '/api/login') return next(req);
  return next(req.clone({ setHeaders: { 'X-Auth-Token': token } })).pipe(
    tap({
      error: (err: { status?: number }) => {
        if (err.status === 401 && auth.token() === token) auth.logout();
      },
    }),
  );
};
