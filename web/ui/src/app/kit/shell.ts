import { BreakpointObserver } from '@angular/cdk/layout';
import { ChangeDetectionStrategy, Component, inject, input, signal } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { MatSidenavModule } from '@angular/material/sidenav';
import { NavigationEnd, Router, RouterLink, RouterLinkActive } from '@angular/router';
import { filter, map } from 'rxjs';
import { NgTemplateOutlet } from '@angular/common';
import { BadgeStatus } from './badge';
import { Icon } from './icon';
import { GK_LABELS } from './locale';

export interface NavItem {
  /** Stable id for tracking. */
  id: string;
  label: string;
  icon?: string;
  /** Router link; items without one are group headings. */
  link?: string;
  /** Exact match for the active state (default: prefix match). */
  exact?: boolean;
  /** Status dot after the label. */
  dot?: BadgeStatus;
  /** Muted: shown greyed out, such as a device that is offline. */
  muted?: boolean;
  /** Small text after the label (a count, a revision). */
  hint?: string;
  /** Children are shown when `expanded` is true or for group headings. */
  children?: NavItem[];
  expanded?: boolean;
}

/**
 * Shell is the app frame: side menu on desktop, a drawer behind a slim bar on
 * mobile (≤ 900 px). The menu shares the page background; the active item gets
 * a light fill. Project content into the main area; `[gkShellFooter]` content
 * sits at the bottom of the menu (theme, language, sign-out).
 */
@Component({
  selector: 'gk-shell',
  imports: [MatSidenavModule, RouterLink, RouterLinkActive, Icon, NgTemplateOutlet],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './shell.html',
  styleUrl: './shell.css',
})
export class Shell {
  readonly items = input.required<readonly NavItem[]>();
  readonly brand = input('');
  readonly brandIcon = input<string>();
  readonly brandLink = input('/');

  protected readonly labels = inject(GK_LABELS);
  protected readonly mobile = toSignal(
    inject(BreakpointObserver)
      .observe('(max-width: 900px)')
      .pipe(map((s) => s.matches)),
    { initialValue: false },
  );
  protected readonly open = signal(false);

  constructor() {
    inject(Router)
      .events.pipe(filter((e) => e instanceof NavigationEnd))
      .subscribe(() => this.open.set(false));
  }
}
