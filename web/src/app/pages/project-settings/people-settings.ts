import { ChangeDetectionStrategy, Component, computed, inject, signal } from '@angular/core';
import { Access } from '../../core/access';
import { Api, apiError, type Person, type Role } from '../../core/api';
import { ago, fullDate } from '../../core/format';
import { around, I18n } from '../../core/i18n';
import { Session } from '../../core/session';
import { Avatar } from '../../ui/avatar';
import { ConfirmDialog } from '../../ui/confirm-dialog';
import { Icon } from '../../ui/icon';
import { Pick, type PickOption } from '../../ui/pick';

interface Row {
  p: Person;
  you: boolean;
  seen: string;
  seenTitle: string;
  admin: boolean;
  /** Es el único administrador: no se le puede quitar el rol. */
  lastAdmin: boolean;
}

/**
 * Ajustes → Personas: quién ha entrado y con qué rol. Un administrador cambia
 * roles y quita el acceso; un miembro solo ve la lista.
 */
@Component({
  selector: 'app-people-settings',
  imports: [Icon, Avatar, Pick, ConfirmDialog],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './people-settings.html',
  styleUrls: ['./settings.css', './people-settings.css'],
})
export class PeopleSettings {
  private readonly api = inject(Api);
  private readonly session = inject(Session);
  protected readonly access = inject(Access);
  protected readonly t = inject(I18n).t;

  protected readonly people = signal<Person[] | null>(null);
  private readonly failure = signal<unknown>(null);
  protected readonly error = computed(() =>
    this.failure() === null ? '' : apiError(this.failure()),
  );
  protected readonly saving = signal('');
  protected readonly notice = signal('');
  protected readonly confirming = signal<Person | null>(null);
  protected readonly revoking = signal(false);
  protected readonly revokeError = signal('');
  protected readonly cli = computed(() => around('people.cli', 'cmd'));

  protected readonly roles = computed<PickOption[]>(() => [
    { value: 'admin', label: this.t('role.admin') },
    { value: 'member', label: this.t('role.member') },
  ]);

  protected readonly rows = computed<Row[]>(() => {
    const list = this.people() ?? [];
    const admins = list.filter((p) => p.role === 'admin').length;
    const me = this.session.info()?.user?.login;
    return list.map((p) => ({
      p,
      you: p.login === me,
      seen: this.t('people.lastLogin', { when: ago(p.last_login_at) }),
      seenTitle: fullDate(p.last_login_at),
      admin: p.role === 'admin',
      lastAdmin: p.role === 'admin' && admins === 1,
    }));
  });

  constructor() {
    this.load();
  }

  protected load(): void {
    this.failure.set(null);
    this.people.set(null);
    this.api.people().subscribe({
      next: (page) => this.people.set(page.data),
      error: (err) => {
        this.failure.set(err);
        this.people.set([]);
      },
    });
  }

  protected setRole(p: Person, role: string): void {
    if (role === p.role || (role !== 'admin' && role !== 'member')) {
      return;
    }
    this.saving.set(p.login);
    this.notice.set('');
    this.api.setRole(p.login, role as Role).subscribe({
      next: () => {
        this.saving.set('');
        this.people.set(
          (this.people() ?? []).map((x) =>
            x.login === p.login ? { ...x, role: role as Role } : x,
          ),
        );
        // Si te lo quitas a ti, el panel deja de enseñarte lo de administrador.
        if (p.login === this.session.info()?.user?.login) {
          void this.access.load(true);
        }
      },
      error: (err) => {
        this.saving.set('');
        this.notice.set(this.t('people.roleFailed', { error: apiError(err) }));
      },
    });
  }

  protected ask(p: Person): void {
    this.revokeError.set('');
    this.confirming.set(p);
  }

  protected revoke(): void {
    const p = this.confirming();
    if (!p) {
      return;
    }
    this.revoking.set(true);
    this.revokeError.set('');
    this.api.revokePerson(p.login).subscribe({
      next: () => {
        this.revoking.set(false);
        this.confirming.set(null);
        this.notice.set(this.t('people.revoked', { login: p.login }));
      },
      error: () => {
        this.revoking.set(false);
        this.revokeError.set(this.t('people.revokeFailed'));
      },
    });
  }
}
