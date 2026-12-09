import { ChangeDetectionStrategy, Component, computed, inject, input, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { Router } from '@angular/router';
import { TranslatePipe } from '@ngx-translate/core';
import { Auth, AuthMethods } from '../../core/auth';
import { Icon } from '../../kit';

const REASONS = ['forbidden', 'denied', 'expired', 'unavailable', 'failed'];

/** safeReturn keeps the page to come back to on this site. */
function safeReturn(url: string | undefined | null): string {
  return url && url.startsWith('/') && !url.startsWith('//') && !url.startsWith('/login') ? url : '/overview';
}

/**
 * LoginPage is all a visitor without a session sees. Signing in with a
 * Wattbrews account is a full-page round trip through evsys-back; the server
 * comes back here with the session token in the URL fragment. The fallback
 * sign-in uses the username and password from the server config.
 */
@Component({
  selector: 'gk-login',
  imports: [FormsModule, MatFormFieldModule, MatInputModule, MatButtonModule, TranslatePipe, Icon],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './login.html',
  styleUrl: './login.css',
})
export class LoginPage {
  readonly returnUrl = input<string>();
  /** error is the reason the server sent the browser back with, from ?error=. */
  readonly reason = input<string>(undefined, { alias: 'error' });

  private readonly auth = inject(Auth);
  private readonly router = inject(Router);
  protected readonly unreachable = inject(Auth).unreachable;

  protected readonly methods = signal<AuthMethods | null>(null);
  protected readonly fallbackOpen = signal(false);
  protected readonly username = signal('');
  protected readonly password = signal('');
  protected readonly error = signal<string | null>(null);
  protected readonly loading = signal(false);
  protected readonly completing = signal(false);

  protected readonly reasonKey = computed(() => {
    const r = this.reason();
    if (!r) return null;
    return `login.reason.${REASONS.includes(r) ? r : 'failed'}`;
  });
  protected readonly wattbrewsHref = computed(() => this.auth.wattbrewsUrl(safeReturn(this.returnUrl())));
  /** The fallback form is open when asked for, or when it is the only way in. */
  protected readonly showFallback = computed(() => {
    const m = this.methods();
    return !!m?.local && (this.fallbackOpen() || !m.wattbrews);
  });

  constructor() {
    const fragment = new URLSearchParams(location.hash.slice(1));
    const token = fragment.get('session');
    if (token) {
      // Out of the address bar and the history before anything else.
      history.replaceState(history.state, '', '/login');
      this.complete(token, fragment.get('return'));
      return;
    }
    if (this.auth.loggedIn()) {
      queueMicrotask(() => this.router.navigateByUrl(safeReturn(this.returnUrl())));
      return;
    }
    this.auth
      .methods()
      .then((m) => this.methods.set(m))
      .catch(() => this.methods.set({ wattbrews: false, local: true }));
  }

  private async complete(token: string, returnTo: string | null): Promise<void> {
    this.completing.set(true);
    try {
      await this.auth.completeSignIn(token);
      this.router.navigateByUrl(safeReturn(returnTo));
    } catch {
      this.completing.set(false);
      this.error.set('auth.failed');
      this.auth.methods().then((m) => this.methods.set(m)).catch(() => undefined);
    }
  }

  /** retry asks the server again about a stored session it could not confirm. */
  protected async retry(): Promise<void> {
    this.loading.set(true);
    await this.auth.init();
    this.loading.set(false);
    if (this.auth.loggedIn()) this.router.navigateByUrl(safeReturn(this.returnUrl()));
  }

  protected async submit(): Promise<void> {
    this.error.set(null);
    this.loading.set(true);
    try {
      await this.auth.loginLocal(this.username(), this.password());
      this.router.navigateByUrl(safeReturn(this.returnUrl()));
    } catch (err) {
      this.error.set(err instanceof Error ? err.message : 'auth.failed');
    } finally {
      this.loading.set(false);
    }
  }
}
