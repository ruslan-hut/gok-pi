import { ChangeDetectionStrategy, Component, inject, input, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { Router, RouterLink } from '@angular/router';
import { TranslatePipe } from '@ngx-translate/core';
import { Auth } from '../../core/auth';

@Component({
  selector: 'gk-login',
  imports: [FormsModule, MatFormFieldModule, MatInputModule, MatButtonModule, RouterLink, TranslatePipe],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './login.html',
  styleUrl: './login.css',
})
export class LoginPage {
  readonly returnUrl = input<string>();

  private readonly auth = inject(Auth);
  private readonly router = inject(Router);

  protected readonly username = signal('');
  protected readonly password = signal('');
  protected readonly error = signal<string | null>(null);
  protected readonly loading = signal(false);

  protected async submit(): Promise<void> {
    this.error.set(null);
    this.loading.set(true);
    try {
      await this.auth.login(this.username(), this.password());
      const target = this.returnUrl();
      this.router.navigateByUrl(target && target.startsWith('/') ? target : '/overview');
    } catch (err) {
      this.error.set(err instanceof Error ? err.message : 'auth.failed');
    } finally {
      this.loading.set(false);
    }
  }
}
