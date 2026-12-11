import { ChangeDetectionStrategy, Component, computed, inject, signal } from '@angular/core';
import { Access } from '../../core/access';
import {
  Api,
  type ApiToken,
  apiError,
  type Project,
  type TokenInput,
  type TokenScope,
} from '../../core/api';
import { copyText } from '../../core/clipboard';
import { ago, fullDate, shortDate, utcDate } from '../../core/format';
import { I18n, type Key } from '../../core/i18n';
import { ConfirmDialog } from '../../ui/confirm-dialog';
import { Icon } from '../../ui/icon';

/** La caducidad que propone el formulario; se puede cambiar o quitar. */
export const DEFAULT_EXPIRY_DAYS = 90;

const SCOPES: { value: TokenScope; label: Key; hint: Key; icon: string }[] = [
  { value: 'read', label: 'tokens.scope.read', hint: 'tokens.scope.readHint', icon: 'eye' },
  {
    value: 'write',
    label: 'tokens.scope.write',
    hint: 'tokens.scope.writeHint',
    icon: 'pencil-simple-line',
  },
  {
    value: 'admin',
    label: 'tokens.scope.admin',
    hint: 'tokens.scope.adminHint',
    icon: 'shield-check',
  },
];

const SCOPE_BADGE: Record<TokenScope, string> = {
  read: 'sp-badge--gray',
  write: 'sp-badge--yellow',
  admin: 'sp-badge--red',
};

interface Draft {
  name: string;
  scope: TokenScope;
  allProjects: boolean;
  projects: ReadonlySet<number>;
  expires: boolean;
  /** AAAA-MM-DD; ese día, a las 00:00 UTC, deja de valer. */
  date: string;
}

interface Row {
  tok: ApiToken;
  active: boolean;
  badge: string;
  scope: Key;
  projects: string;
  meta: string;
  metaTitle: string;
  status: string;
}

function isoDay(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

/** La fecha que propone el formulario: dentro de 90 días. */
export function defaultExpiry(now = new Date()): string {
  const d = new Date(now);
  d.setDate(d.getDate() + DEFAULT_EXPIRY_DAYS);
  return isoDay(d);
}

/**
 * Cuándo deja de valer un token que caduca el día date: a las 00:00 UTC de
 * ese día, como con `mothlog tokens create --expires AAAA-MM-DD`.
 */
export function expiryInstant(date: string): string {
  const [y, m, d] = date.split('-').map(Number);
  return new Date(Date.UTC(y, m - 1, d)).toISOString();
}

/**
 * Ajustes → Tokens de API: crearlos con su alcance, sus proyectos y su
 * caducidad, verlos y revocarlos. Un miembro ve y revoca los suyos y no puede
 * crear tokens admin; un administrador, todos.
 */
@Component({
  selector: 'app-token-settings',
  imports: [Icon, ConfirmDialog],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './token-settings.html',
  styleUrls: ['./settings.css', './token-settings.css'],
})
export class TokenSettings {
  private readonly api = inject(Api);
  protected readonly access = inject(Access);
  protected readonly t = inject(I18n).t;

  protected readonly tokens = signal<ApiToken[] | null>(null);
  protected readonly projects = signal<Project[]>([]);
  private readonly failure = signal<unknown>(null);
  protected readonly error = computed(() =>
    this.failure() === null ? '' : apiError(this.failure()),
  );

  /** El formulario de un token nuevo, mientras está abierto. */
  protected readonly draft = signal<Draft | null>(null);
  protected readonly creating = signal(false);
  protected readonly createError = signal('');
  /** El token recién creado, en claro: se enseña una vez. */
  protected readonly secret = signal<{ name: string; value: string } | null>(null);
  protected readonly copied = signal(false);

  protected readonly confirming = signal<ApiToken | null>(null);
  protected readonly revoking = signal(false);
  protected readonly revokeError = signal('');

  /** Los alcances que puede dar quien crea: nadie da más de lo que tiene. */
  protected readonly scopes = computed(() =>
    SCOPES.filter((s) => s.value !== 'admin' || this.access.isAdmin()),
  );
  protected readonly minDate = computed(() => isoDay(new Date(Date.now() + 86_400_000)));
  protected readonly invalid = computed(() => {
    const d = this.draft();
    return (
      !d ||
      d.name.trim() === '' ||
      (!d.allProjects && d.projects.size === 0) ||
      (d.expires && d.date === '')
    );
  });

  protected readonly rows = computed<Row[]>(() => {
    const names = new Map(this.projects().map((p) => [p.id, p.name]));
    return (this.tokens() ?? []).map((tok) => {
      const active = !tok.revoked_at && !tok.expired;
      const who = tok.created_by
        ? this.t('tokens.by', { login: tok.created_by })
        : this.t('tokens.noOwner');
      const used = tok.last_used_at
        ? this.t('tokens.lastUsed', { when: ago(tok.last_used_at) })
        : this.t('tokens.neverUsed');
      let status = this.t('tokens.never');
      if (tok.revoked_at) {
        status = this.t('tokens.revokedOn', { date: shortDate(tok.revoked_at) });
      } else if (tok.expires_at) {
        status = this.t(tok.expired ? 'tokens.expiredOn' : 'tokens.expiresOn', {
          date: utcDate(tok.expires_at),
        });
      }
      return {
        tok,
        active,
        badge: SCOPE_BADGE[tok.scope],
        scope: SCOPES.find((s) => s.value === tok.scope)?.label ?? 'tokens.scope.read',
        projects:
          tok.projects === null
            ? this.t('tokens.allProjects')
            : tok.projects.map((id) => names.get(id) ?? `#${id}`).join(', '),
        meta: `${this.t('tokens.createdAt', { when: ago(tok.created_at) })} ${who} · ${used}`,
        metaTitle: fullDate(tok.created_at),
        status,
      };
    });
  });

  constructor() {
    this.load();
    this.api.projects().subscribe({ next: (page) => this.projects.set(page.data) });
  }

  protected load(): void {
    this.failure.set(null);
    this.tokens.set(null);
    this.api.tokens().subscribe({
      next: (page) => this.tokens.set(page.data),
      error: (err) => {
        this.failure.set(err);
        this.tokens.set([]);
      },
    });
  }

  protected open(): void {
    this.secret.set(null);
    this.createError.set('');
    this.draft.set({
      name: '',
      scope: 'read',
      allProjects: true,
      projects: new Set(),
      expires: true,
      date: defaultExpiry(),
    });
  }

  protected patch(change: Partial<Draft>): void {
    const d = this.draft();
    if (d) {
      this.draft.set({ ...d, ...change });
    }
  }

  protected toggleProject(id: number, on: boolean): void {
    const d = this.draft();
    if (!d) {
      return;
    }
    const next = new Set(d.projects);
    if (on) {
      next.add(id);
    } else {
      next.delete(id);
    }
    this.patch({ projects: next });
  }

  protected create(): void {
    const d = this.draft();
    if (!d || this.invalid()) {
      return;
    }
    const input: TokenInput = {
      name: d.name.trim(),
      scope: d.scope,
      projects: d.allProjects
        ? null
        : this.projects()
            .map((p) => p.id)
            .filter((id) => d.projects.has(id)),
      expires_at: d.expires ? expiryInstant(d.date) : null,
    };
    this.creating.set(true);
    this.createError.set('');
    this.api.createToken(input).subscribe({
      next: ({ token, secret }) => {
        this.creating.set(false);
        this.draft.set(null);
        this.copied.set(false);
        this.secret.set({ name: token.name, value: secret });
        this.tokens.set([{ ...token, expired: false }, ...(this.tokens() ?? [])]);
      },
      error: (err) => {
        this.creating.set(false);
        this.createError.set(this.t('tokens.createFailed', { error: apiError(err) }));
      },
    });
  }

  protected async copy(value: string): Promise<void> {
    try {
      await copyText(Promise.resolve(value));
      this.copied.set(true);
    } catch {
      this.copied.set(false);
    }
  }

  protected ask(tok: ApiToken): void {
    this.revokeError.set('');
    this.confirming.set(tok);
  }

  protected revoke(): void {
    const tok = this.confirming();
    if (!tok) {
      return;
    }
    this.revoking.set(true);
    this.revokeError.set('');
    this.api.revokeToken(tok.id).subscribe({
      next: () => this.revoked(tok),
      error: (err: { status?: number }) => {
        if (err?.status === 404) {
          this.revoked(tok);
          return;
        }
        this.revoking.set(false);
        this.revokeError.set(this.t('tokens.revokeFailed'));
      },
    });
  }

  private revoked(tok: ApiToken): void {
    this.revoking.set(false);
    this.confirming.set(null);
    const now = new Date().toISOString();
    this.tokens.set(
      (this.tokens() ?? []).map((x) => (x.id === tok.id ? { ...x, revoked_at: now } : x)),
    );
  }
}
