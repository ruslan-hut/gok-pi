import { ChangeDetectionStrategy, Component, input, signal } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { MatTooltip } from '@angular/material/tooltip';
import { TranslatePipe } from '@ngx-translate/core';
import { Icon } from '../../../kit';

/** CopyButton copies text to the clipboard and confirms with a check mark. */
@Component({
  selector: 'gk-copy-button',
  imports: [MatButtonModule, MatTooltip, Icon, TranslatePipe],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <button
      matIconButton
      type="button"
      [disabled]="!text()"
      (click)="copy()"
      [matTooltip]="(copied() ? 'common.copied' : 'common.copy') | translate"
      [attr.aria-label]="'common.copy' | translate"
    >
      <gk-icon [name]="copied() ? 'check' : 'content_copy'" [size]="18" />
    </button>
  `,
})
export class CopyButton {
  readonly text = input('');
  protected readonly copied = signal(false);

  protected async copy(): Promise<void> {
    const text = this.text();
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      this.copied.set(true);
      setTimeout(() => this.copied.set(false), 1500);
    } catch {
      // Clipboard denied: nothing useful to tell the user.
    }
  }
}
