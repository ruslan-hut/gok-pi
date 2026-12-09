import { ChangeDetectionStrategy, Component, input, output, signal } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { TranslatePipe } from '@ngx-translate/core';
import { Icon } from '../../../kit';

/** Advanced edits the whole draft as JSON; it feeds the same Save as the forms. */
@Component({
  selector: 'gk-config-advanced',
  imports: [MatButtonModule, MatFormFieldModule, MatInputModule, TranslatePipe, Icon],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="head">
      <div>
        <h2>{{ 'configure.sections.advanced' | translate }}</h2>
        <p class="intro">{{ 'configure.advanced.intro' | translate }}</p>
      </div>
      <button matButton="outlined" type="button" (click)="copy()">
        <gk-icon [name]="copied() ? 'check' : 'content_copy'" />{{ (copied() ? 'common.copied' : 'common.copy') | translate }}
      </button>
    </div>
    <mat-form-field class="editor">
      <mat-label>{{ 'configure.advanced.label' | translate }}</mat-label>
      <textarea
        matInput
        rows="28"
        spellcheck="false"
        [disabled]="disabled()"
        [value]="draft()"
        (input)="draftChange.emit($any($event.target).value)"
      ></textarea>
    </mat-form-field>
  `,
  styleUrl: './sections.css',
  styles: `
    .editor textarea {
      font-family: var(--font-mono);
      font-size: var(--text-md);
      line-height: 1.5;
    }
  `,
})
export class Advanced {
  readonly draft = input('');
  readonly disabled = input(false);
  readonly draftChange = output<string>();

  protected readonly copied = signal(false);

  protected async copy(): Promise<void> {
    try {
      await navigator.clipboard.writeText(this.draft());
      this.copied.set(true);
      setTimeout(() => this.copied.set(false), 1500);
    } catch {
      // Clipboard unavailable (insecure context); nothing to do.
    }
  }
}
