import { NgTemplateOutlet } from '@angular/common';
import {
  ChangeDetectionStrategy,
  Component,
  computed,
  effect,
  inject,
  input,
  signal,
  untracked,
} from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { Access } from '../../core/access';
import { Api, apiError, type Project } from '../../core/api';
import { I18n, type Key } from '../../core/i18n';
import { Icon } from '../../ui/icon';
import { Pick, type PickOption } from '../../ui/pick';
import { AlertRules } from './alert-rules';
import { DigestSettings } from './digest-settings';
import { IntegrationsSection } from './integrations';
import { PeopleSettings } from './people-settings';
import { ProjectFilters } from './project-filters';
import { TokenSettings } from './token-settings';

type ProjectSection = 'alerts' | 'filters' | 'integrations' | 'digest';
type WorkspaceSection = 'people' | 'tokens';
type Section = ProjectSection | WorkspaceSection;

/** Las de cada proyecto, solo para administradores. */
const SECTIONS: { value: ProjectSection; label: Key; icon: string }[] = [
  { value: 'alerts', label: 'settings.alerts', icon: 'bell' },
  { value: 'filters', label: 'settings.filters', icon: 'funnel' },
  { value: 'integrations', label: 'settings.integrations', icon: 'plug' },
  { value: 'digest', label: 'settings.digest', icon: 'newspaper' },
];

/** Las de todos los proyectos, para todos: personas y tokens de API. */
const WORKSPACE: { value: WorkspaceSection; label: Key; icon: string }[] = [
  { value: 'people', label: 'settings.people', icon: 'users' },
  { value: 'tokens', label: 'settings.tokens', icon: 'key' },
];

/**
 * Los ajustes: /projects/:id/settings/:section, los de un proyecto, que solo
 * ve un administrador, y /settings/people y /settings/tokens, los de todos.
 * /settings va al primer proyecto o, para un miembro, a sus tokens.
 */
@Component({
  selector: 'app-project-settings',
  imports: [
    NgTemplateOutlet,
    RouterLink,
    Icon,
    Pick,
    AlertRules,
    ProjectFilters,
    IntegrationsSection,
    DigestSettings,
    PeopleSettings,
    TokenSettings,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './project-settings.html',
  styleUrl: './project-settings.css',
})
export class ProjectSettingsPage {
  readonly id = input<string>();
  readonly section = input<string>();

  private readonly api = inject(Api);
  private readonly router = inject(Router);
  private readonly access = inject(Access);
  protected readonly t = inject(I18n).t;
  protected readonly isAdmin = this.access.isAdmin;
  protected readonly sections = SECTIONS;
  protected readonly workspaceSections = WORKSPACE;

  protected readonly projects = signal<Project[] | null>(null);
  private readonly failure = signal<unknown>(null);
  protected readonly error = computed(() =>
    this.failure() === null ? '' : apiError(this.failure()),
  );

  protected readonly projectId = computed(() => Number(this.id()) || 0);
  protected readonly current = computed<Section>(
    () =>
      [...SECTIONS, ...WORKSPACE].find((s) => s.value === this.section())?.value ??
      (this.isAdmin() ? 'alerts' : 'tokens'),
  );
  /** La sección es de todos los proyectos: personas o tokens. */
  protected readonly workspace = computed(() => WORKSPACE.some((s) => s.value === this.current()));
  /** El proyecto al que llevan las pestañas de proyecto: el elegido o el primero. */
  protected readonly tabProject = computed(() => this.project() ?? this.projects()?.[0] ?? null);
  protected readonly project = computed(
    () => this.projects()?.find((p) => p.id === this.projectId()) ?? null,
  );
  protected readonly projectOptions = computed<PickOption[]>(() =>
    (this.projects() ?? []).map((p) => ({ value: String(p.id), label: p.name })),
  );

  constructor() {
    this.load();
    effect(() => {
      const current = this.current();
      if (this.workspace()) {
        // /settings/people y /settings/tokens van sin proyecto.
        if (this.section() !== current) {
          untracked(() => this.goWorkspace(current as WorkspaceSection));
        }
        return;
      }
      // Un miembro no gestiona proyectos: va a sus tokens.
      if (!this.isAdmin()) {
        untracked(() => this.goWorkspace('tokens'));
        return;
      }
      // Sin proyecto en la ruta, o con uno que no existe, se va al primero.
      const ps = this.projects();
      const id = this.projectId();
      if (ps?.length && !ps.some((p) => p.id === id)) {
        untracked(() => this.go(ps[0].id, current as ProjectSection, true));
      }
    });
  }

  protected load(): void {
    this.failure.set(null);
    this.projects.set(null);
    this.api.projects().subscribe({
      next: (page) => this.projects.set(page.data),
      error: (err) => {
        this.failure.set(err);
        this.projects.set([]);
      },
    });
  }

  protected chooseProject(id: string): void {
    this.go(Number(id), this.current() as ProjectSection, false);
  }

  private go(id: number, section: ProjectSection, replaceUrl: boolean): void {
    void this.router.navigate(['/projects', id, 'settings', section], { replaceUrl });
  }

  private goWorkspace(section: WorkspaceSection): void {
    void this.router.navigate(['/settings', section], { replaceUrl: true });
  }
}
