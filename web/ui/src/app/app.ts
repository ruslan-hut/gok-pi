import { ChangeDetectionStrategy, Component, computed, effect, inject, untracked } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { MatButtonModule } from '@angular/material/button';
import { MatTooltip } from '@angular/material/tooltip';
import { NavigationEnd, Router, RouterOutlet } from '@angular/router';
import { TranslatePipe } from '@ngx-translate/core';
import { filter, map } from 'rxjs';
import { Agents, deviceLabel } from './core/agents';
import { Auth } from './core/auth';
import { Language, LANGUAGES, AppLanguage } from './core/language';
import { BrowserOnline } from './core/online';
import { SwUpdates } from './core/sw-update';
import { Theme } from './core/theme';
import { Icon, NavItem, Segmented, Shell } from './kit';

@Component({
  selector: 'gk-root',
  imports: [RouterOutlet, Shell, Icon, Segmented, TranslatePipe, MatButtonModule, MatTooltip],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './app.html',
  styleUrl: './app.css',
})
export class App {
  protected readonly agents = inject(Agents);
  protected readonly auth = inject(Auth);
  protected readonly theme = inject(Theme);
  protected readonly language = inject(Language);
  protected readonly online = inject(BrowserOnline).online;
  protected readonly updates = inject(SwUpdates);
  private readonly router = inject(Router);

  private readonly url = toSignal(
    this.router.events.pipe(
      filter((e) => e instanceof NavigationEnd),
      map((e) => e.urlAfterRedirects),
    ),
    { initialValue: this.router.url },
  );

  protected readonly isLogin = computed(() => this.url().startsWith('/login'));

  constructor() {
    // A session that ends mid-visit (expired, revoked, server restart) moves
    // to the sign-in page, which brings the user back here afterwards.
    let wasLoggedIn = this.auth.loggedIn();
    effect(() => {
      const loggedIn = this.auth.loggedIn();
      if (wasLoggedIn && !loggedIn) {
        untracked(() => {
          const url = this.router.url;
          if (!url.startsWith('/login')) this.router.navigate(['/login'], { queryParams: { returnUrl: url } });
        });
      }
      wasLoggedIn = loggedIn;
    });
  }

  protected readonly languageOptions = LANGUAGES.map((l) => ({ value: l, label: l.toUpperCase() }));

  protected readonly nav = computed<NavItem[]>(() => {
    const t = (k: string) => this.language.t(k);
    const active = /^\/devices\/([^/]+)/.exec(this.url())?.[1];
    const devices: NavItem[] = this.agents.list().map((a) => {
      const id = a.agent.id;
      const base = `/devices/${encodeURIComponent(id)}`;
      return {
        id,
        label: deviceLabel(a),
        icon: 'battery_full',
        link: `${base}/monitor`,
        dot: a.connected === false ? 'offline' : a.telemetry_stalled ? 'warning' : 'ok',
        muted: a.connected === false,
        expanded: active !== undefined && decodeURIComponent(active) === id,
        children: [
          { id: `${id}-monitor`, label: t('nav.monitor'), link: `${base}/monitor` },
          { id: `${id}-config`, label: t('nav.config'), link: `${base}/config` },
          { id: `${id}-service`, label: t('nav.service'), link: `${base}/service` },
        ],
      };
    });
    const items: NavItem[] = [
      { id: 'overview', label: t('nav.overview'), icon: 'dashboard', link: '/overview' },
      { id: 'sites', label: t('nav.sites'), children: devices },
      { id: 'electricity', label: t('nav.electricity'), icon: 'electric_bolt', link: '/electricity' },
    ];
    items.push({ id: 'sessions', label: t('nav.sessions'), icon: 'history', link: '/sessions' });
    items.push({ id: 'settings', label: t('nav.settings'), icon: 'tune', link: '/settings' });
    return items;
  });

  protected setLanguage(lang: AppLanguage | undefined): void {
    if (lang) this.language.set(lang);
  }

  protected async logout(): Promise<void> {
    // Leave first, while the session lasts, so an unsaved draft still asks.
    if (await this.router.navigateByUrl('/login')) this.auth.logout();
  }
}
