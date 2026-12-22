import { HttpClient, HttpParams } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import type { Observable } from 'rxjs';
import { lang, t } from './i18n';
import { API_ERRORS_ES } from './i18n/api-errors';

export type IssueStatus = 'open' | 'resolved' | 'resolved_next' | 'silenced';
export type StatusFilter = IssueStatus | 'all';
export type IssueSort = 'last_seen' | 'first_seen' | 'count';

export interface DayCount {
  date: string;
  count: number;
}

export interface ValueCount {
  value: string;
  count: number;
}

export interface Issue {
  id: number;
  project_id: number;
  project: string;
  title: string;
  culprit: string;
  type: string;
  level: string;
  status: IssueStatus;
  count: number;
  /** Usuarios distintos afectados, por id, email o IP. */
  user_count: number;
  first_seen: string;
  last_seen: string;
  last_release: string | null;
  resolved_in_release: string | null;
  last_regression: string | null;
  /** La release del primer evento. */
  first_release?: string | null;
  /** La release cuyo despliegue lo resolvió, si estaba en resolved_next. */
  fixed_in_release?: string | null;
  /** Quién lo lleva; null, nadie. */
  assignee?: Assignee | null;
  daily?: DayCount[];
}

/**
 * Lo que tiene que coincidir para que fusionar no reabra: el estado y, si
 * está resuelto, la release con que se decide si un evento lo reabre (la del
 * despliegue que lo resolvió o, en resolved_next, la que tenía al resolverse).
 */
export function mergeState(
  i: Pick<Issue, 'status' | 'resolved_in_release' | 'fixed_in_release'>,
): string {
  switch (i.status) {
    case 'resolved':
      return `resolved ${i.fixed_in_release ?? ''}`;
    case 'resolved_next':
      return `resolved_next ${i.resolved_in_release ?? ''}`;
  }
  return i.status;
}

/** Una persona (por su login) o un token a quien se asigna un error. */
export interface Assignee {
  name: string;
  kind: 'user' | 'token';
  /** El nombre de la persona, si no es su login. */
  display_name?: string;
  avatar_url?: string | null;
  /** false si el token se ha revocado. */
  active: boolean;
}

export interface Frame {
  filename?: string;
  abs_path?: string;
  function?: string;
  module?: string;
  lineno?: number;
  colno?: number;
  in_app?: boolean;
  pre_context?: string[];
  context_line?: string;
  post_context?: string[];
  minified?: { filename: string; lineno: number; colno: number };
  /** El nombre original de la función, cuando un source map lo da. */
  original_function?: string;
}

export interface ExceptionValue {
  type?: string;
  value?: string;
  module?: string;
  mechanism?: { type?: string; handled?: boolean };
  frames?: Frame[];
}

export interface SentryEvent {
  event_id: string;
  timestamp: string;
  platform?: string;
  level: string;
  logger?: string;
  release?: string;
  environment?: string;
  sdk: { name: string; version: string };
  message?: string;
  exceptions?: ExceptionValue[];
  tags?: Record<string, string>;
  user?: { id?: string; email?: string; username?: string; ip_address?: string };
  request?: { method?: string; url?: string };
  transaction?: string;
  server_name?: string;
  breadcrumbs?: unknown;
  contexts?: unknown;
  /** Los datos sueltos que mandó el SDK, como los campos de un log. */
  extra?: unknown;
}

export interface StoredEvent {
  id: number;
  issue_id: number;
  project_id: number;
  event_id: string;
  occurred_at: string;
  received_at: string;
  event: SentryEvent;
}

export type LinkProvider = 'linear' | 'github';
export type LinkKind = 'issue' | 'pull_request';
export type LinkState = 'open' | 'closed' | 'canceled' | 'merged';

/** Una issue de Linear o una issue o un PR de GitHub enlazados al error. */
export interface IssueLink {
  id: number;
  issue_id: number;
  provider: LinkProvider;
  kind: LinkKind;
  external_id: string;
  identifier: string;
  url: string;
  /** Vacío mientras no se sabe su estado allí. */
  state: LinkState | '';
  /** El nombre del estado allí: «Done», «In Progress». */
  state_name: string;
  /** Quién la creó a mano; sin él, la crearon los avisos. */
  author?: Actor;
  created_at: string;
  updated_at: string;
}

export interface IssueDetail extends Issue {
  latest_event: StoredEvent | null;
  daily: DayCount[];
  top_values: Record<string, ValueCount[]>;
  links?: IssueLink[];
}

export interface IntegrationStatus {
  webhook_url: string;
  /** El servidor tiene el secreto con el que comprueba las firmas. */
  secret_set: boolean;
  /** El servidor puede escribir allí: LINEAR_API_KEY o GITHUB_TOKEN. */
  token_set: boolean;
  last_delivery: string | null;
}

export interface Integrations {
  linear: IntegrationStatus;
  github: IntegrationStatus;
}

export interface EventSummary {
  id: number;
  event_id: string;
  occurred_at: string;
  received_at: string;
  release: string;
  environment: string;
  user: string;
  message: string;
}

export interface Actor {
  name: string;
  /** user: una persona con sesión; token: un token de la API o del MCP. */
  kind: 'user' | 'token';
  /** La aplicación conectada por la que actuó la persona, si fue por una. */
  via?: string;
}

export interface IssueComment {
  id: number;
  issue_id: number;
  author: Actor;
  body: string;
  created_at: string;
  /** Si es de quien pregunta: solo puede borrar los suyos. */
  mine: boolean;
}

export type ChangeSource = 'ui' | 'api' | 'mcp' | 'ingest' | 'deploy' | 'linear' | 'github' | 'cli';

/** Un comentario, un cambio de estado, una asignación, una issue creada a mano o que Linear no encuentra, una fusión o una separación del historial de un error. */
export interface HistoryEntry {
  type: 'comment' | 'status' | 'assignment' | 'link' | 'link_missing' | 'merge' | 'unmerge';
  id: number;
  at: string;
  /** Vacío en los cambios de la ingesta y de los despliegues. */
  author: Actor | null;
  body?: string;
  mine?: boolean;
  source?: ChangeSource;
  from?: IssueStatus;
  to?: IssueStatus;
  release?: string;
  /** El comentario que se dejó con el cambio. */
  comment?: IssueComment;
  /** En las asignaciones: a quién (sin él, desasignar) y quién lo llevaba. */
  assignee?: Actor;
  previous?: Actor;
  /** En las issues de Linear creadas a mano y en las que Linear no encuentra. */
  link?: IssueLink;
  /** En las fusiones y separaciones: la huella y el otro issue. */
  fingerprint?: string;
  other_issue_id?: number;
  other_title?: string;
}

/** Un issue que sale con otro en la misma traza y el mismo span. */
export interface RelatedIssue extends Issue {
  /** En cuántos spans distintos han coincidido. */
  together: number;
  last_together: string;
}

export interface RelatedIssues {
  issue_id: number;
  data: RelatedIssue[];
  /** Aún quedan eventos de antes sin traza: puede haber más. */
  pending: boolean;
}

/** La huella de un issue fusionado en otro. */
export interface MergedFingerprint {
  fingerprint: string;
  grouping_version: number;
  origin_issue_id: number;
  title: string;
  culprit: string;
  count: number;
  first_seen: string;
  last_seen: string;
  merged_at: string;
  /** El estado con el que vuelve si se separa. */
  status: IssueStatus;
}

export interface TagValue {
  value: string;
  count: number;
  percent: number;
  last_seen: string;
}

export interface TagDistribution {
  key: string;
  total: number;
  distinct: number;
  values: TagValue[];
}

export interface IssueTags {
  issue_id: number;
  events: number;
  user_count: number;
  tags: TagDistribution[];
}

export interface TagKey {
  key: string;
  issues: number;
}

export interface TagValueCount {
  value: string;
  issues: number;
  count: number;
}

/** El error de sintaxis de una búsqueda, como lo da la API con 400. */
export interface QueryError {
  code: string;
  position: number;
  key?: string;
  value?: string;
}

export interface Page<T> {
  data: T[];
  next_cursor?: string;
}

export interface Project {
  id: number;
  name: string;
  dsn: string;
}

export interface Deploy {
  id: number;
  environment: string;
  deployed_at: string;
}

export interface Release {
  id: number;
  project_id: number;
  project: string;
  version: string;
  first_seen: string;
  finalized_at: string | null;
  deploys: Deploy[];
  new_issues: number;
  issues: number;
  regressions: number;
  events: number;
  last_event: string | null;
  health: ReleaseHealth;
  health_by_environment: ReleaseHealth[];
}

/**
 * Las sesiones de una release en un entorno ('' es en todos). Los porcentajes
 * van de 0 a 1 y son null sin sesiones o sin usuarios; adoption, sin sesiones
 * del proyecto en las últimas 24 h.
 */
export interface ReleaseHealth {
  environment: string;
  sessions: number;
  sessions_errored: number;
  sessions_crashed: number;
  sessions_abnormal: number;
  users: number;
  users_crashed: number;
  crash_free_sessions: number | null;
  crash_free_users: number | null;
  sessions_24h: number;
  adoption: number | null;
}

/** Una hora de la serie de sesiones, por la hora en que empezaron. */
export interface HealthHour {
  hour: string;
  sessions: number;
  sessions_errored: number;
  sessions_crashed: number;
  sessions_abnormal: number;
  crash_free_sessions: number | null;
}

/** Un issue en el detalle de una release, con sus eventos en ella (o en la anterior, si dejó de salir). */
export interface ReleaseIssue extends Issue {
  release_events: number;
  release_last_seen: string;
}

export interface ReleaseDetail extends Release {
  previous: string | null;
  next: string | null;
  new: ReleaseIssue[];
  continued: ReleaseIssue[];
  regressed: ReleaseIssue[];
  stopped: ReleaseIssue[];
  health_series: HealthHour[];
}

export interface Environment {
  name: string;
  issues: number;
  events: number;
  last_seen: string;
}

export interface ReleaseQuery {
  project?: string;
  environment?: string;
  cursor?: string;
  limit?: number;
}

export type ActionType =
  | 'slack'
  | 'linear'
  | 'email'
  | 'discord'
  | 'telegram'
  | 'ntfy'
  | 'webhook'
  | 'github';

export interface RuleAction {
  id: string;
  type: ActionType;
  url?: string;
  team_id?: string;
  label_ids?: string[];
  to?: string[];
  bot_token?: string;
  chat_id?: string;
  token?: string;
  secret?: string;
  /** dueño/repo de la acción de GitHub, con sus etiquetas. */
  repo?: string;
  labels?: string[];
}

export interface CronCondition {
  failed: boolean;
  missed: boolean;
  timeout: boolean;
  recovered: boolean;
  /** Slugs; vacío, todos los del proyecto. */
  monitors: string[];
}

export interface UptimeCondition {
  down: boolean;
  up: boolean;
  /** Slugs; vacío, todos los del proyecto. */
  monitors: string[];
}

export interface RuleConditions {
  new: boolean;
  regressed: boolean;
  frequency: { events: number; window_minutes: number } | null;
  users: { users: number } | null;
  cron?: CronCondition | null;
  uptime?: UptimeCondition | null;
  environments: string[];
  levels: string[];
  tags: { key: string; value: string }[];
}

export interface Rule {
  id: number;
  project_id: number;
  name: string;
  enabled: boolean;
  conditions: RuleConditions;
  actions: RuleAction[];
  throttle_minutes: number;
  created_at?: string;
  updated_at?: string;
}

export type RuleInput = Omit<Rule, 'id' | 'project_id' | 'created_at' | 'updated_at'>;

export type DigestFrequency = 'daily' | 'weekly';
export type DigestDestinationType = 'email' | 'slack' | 'webhook';

export interface DigestConfig {
  project_id?: number;
  enabled: boolean;
  frequency: DigestFrequency;
  /** El día del semanal: 0 es domingo y 6 sábado. */
  weekday: number;
  hour: number;
  timezone: string;
  language: 'es' | 'en';
  send_empty: boolean;
  destinations: RuleAction[];
  last_period_end?: string | null;
  last_sent_at?: string | null;
  next_send_at?: string | null;
}

export interface DigestPreview {
  subject: string;
  html: string;
  text: string;
  markdown: string;
  digest: { empty: boolean; period: string; sections: { id: string; title: string }[] };
}

export interface DigestResult {
  id: string;
  type: DigestDestinationType;
  ok: boolean;
  error?: string;
}

export interface Filters {
  messages: string[];
  exception_types: string[];
  browser_extensions: boolean;
  web_crawlers: boolean;
  localhost: boolean;
  environments: string[];
  releases: string[];
  events_per_issue_per_hour: number | null;
  sample_rate: number;
  rate_limit_per_minute: number | null;
}

export type DefaultChannel = 'slack' | 'linear';

/** A qué canales por defecto avisa un proyecto sin reglas de errores. */
export interface DefaultAlerts {
  slack: boolean;
  linear: boolean;
  /** Los canales que tiene configurados el servidor. */
  configured: DefaultChannel[];
  /** Con reglas de errores, los canales por defecto no cuentan. */
  has_rules: boolean;
}

export interface DroppedStats {
  since: string;
  total: number;
  reasons: Record<string, number>;
  daily: { date: string; reason: string; count: number }[];
}

export interface IssueQuery {
  project?: string;
  status?: StatusFilter;
  query?: string;
  environment?: string;
  sort?: IssueSort;
  cursor?: string;
  limit?: number;
}

export type MonitorStatus = 'pending' | 'ok' | 'error' | 'missed' | 'timeout';
export type CheckInStatus = 'in_progress' | 'ok' | 'error' | 'missed' | 'timeout';

/** El horario como lo mandan los SDK: un crontab o cada N unidades. */
export type Schedule =
  | { type: 'crontab'; value: string }
  | { type: 'interval'; value: number; unit: string };

export interface CheckInMark {
  status: CheckInStatus;
  started_at: string;
  duration_ms: number | null;
}

export interface Monitor {
  id: number;
  project_id: number;
  project: string;
  slug: string;
  name: string;
  schedule: Schedule;
  timezone: string;
  checkin_margin: number;
  max_runtime: number;
  environment: string;
  muted: boolean;
  status: MonitorStatus;
  last_checkin_at: string | null;
  next_checkin_at: string | null;
  created_at: string;
  updated_at: string;
  /** Las últimas ejecuciones, de la más nueva a la más vieja; solo en la lista. */
  recent?: CheckInMark[];
}

export interface CheckIn {
  id: number;
  check_in_id: string;
  status: CheckInStatus;
  duration_ms: number | null;
  environment: string;
  release: string;
  expected_at: string | null;
  started_at: string;
  finished_at: string | null;
}

export interface MonitorDetail extends Monitor {
  checkins: CheckIn[];
  next_cursor?: string;
}

export type UptimeStatus = 'pending' | 'up' | 'down';
export type UptimeMethod = 'GET' | 'HEAD';

export interface UptimeCheck {
  checked_at: string;
  ok: boolean;
  status_code: number | null;
  duration_ms: number;
  error?: string;
}

export interface UptimeMonitor {
  id: number;
  project_id: number;
  project: string;
  slug: string;
  name: string;
  url: string;
  method: UptimeMethod;
  interval_seconds: number;
  timeout_seconds: number;
  expected_status: string;
  failure_threshold: number;
  paused: boolean;
  status: UptimeStatus;
  consecutive_failures: number;
  last_checked_at: string | null;
  last_status_code: number | null;
  last_duration_ms: number | null;
  last_error: string;
  next_check_at: string;
  created_at: string;
  updated_at: string;
  down_since: string | null;
  /** Porcentaje del tiempo sin incidente; null sin comprobaciones. */
  uptime_24h: number | null;
  uptime_30d: number | null;
  /** Las últimas comprobaciones, de la más nueva a la más vieja; solo en la lista. */
  recent?: UptimeCheck[];
}

export interface UptimeIncident {
  id: number;
  started_at: string;
  ended_at: string | null;
  duration_ms: number | null;
  first_error: string;
}

export interface ResponseTimes {
  at: string;
  avg_ms: number | null;
  max_ms: number;
  checks: number;
  failures: number;
}

export interface UptimeDetail extends UptimeMonitor {
  incidents: UptimeIncident[];
  checks: UptimeCheck[];
  response_times: ResponseTimes[];
}

export interface UptimeInput {
  name?: string;
  url?: string;
  method?: UptimeMethod;
  interval_seconds?: number;
  timeout_seconds?: number;
  expected_status?: string;
  failure_threshold?: number;
  paused?: boolean;
}

/** Un rol de persona: un miembro ve, comenta, asigna y cambia estados; un administrador, además, lo gestiona todo. */
export type Role = 'admin' | 'member';
/** Lo que puede hacer un token: leer; además comentar, asignar y cambiar estados; o lo de un administrador. */
export type TokenScope = 'read' | 'write' | 'admin';

/** Quien usa el panel, con lo que puede hacer. */
export interface Me {
  kind: 'session' | 'token' | 'oauth';
  name: string;
  scope: TokenScope;
  role?: Role;
  /** Los proyectos que ve; null, todos. */
  projects: number[] | null;
}

export interface Person {
  login: string;
  name: string;
  avatar_url: string | null;
  provider: string;
  last_login_at: string;
  role: Role;
}

export interface ApiToken {
  id: number;
  name: string;
  scope: TokenScope;
  /** Los proyectos que ve; null, todos. */
  projects: number[] | null;
  created_at: string;
  last_used_at: string | null;
  revoked_at: string | null;
  expires_at: string | null;
  expired: boolean;
  /** Quién lo creó; null en los de la línea de órdenes y los de antes. */
  created_by: string | null;
}

export interface TokenInput {
  name: string;
  scope: TokenScope;
  projects: number[] | null;
  expires_at: string | null;
}

const BASE = '/api/0';

@Injectable({ providedIn: 'root' })
export class Api {
  private readonly http = inject(HttpClient);

  projects(): Observable<Page<Project>> {
    return this.http.get<Page<Project>>(`${BASE}/projects/`);
  }

  me(): Observable<Me> {
    return this.http.get<Me>(`${BASE}/me/`);
  }

  people(): Observable<Page<Person>> {
    return this.http.get<Page<Person>>(`${BASE}/people/`);
  }

  setRole(login: string, role: Role): Observable<{ login: string; role: Role }> {
    return this.http.patch<{ login: string; role: Role }>(
      `${BASE}/people/${encodeURIComponent(login)}/`,
      { role },
    );
  }

  /** Cierra sus sesiones y revoca sus aplicaciones del MCP y sus tokens. */
  revokePerson(login: string): Observable<{ login: string; grants: number; tokens: number }> {
    return this.http.post<{ login: string; grants: number; tokens: number }>(
      `${BASE}/people/${encodeURIComponent(login)}/revoke/`,
      null,
    );
  }

  tokens(): Observable<Page<ApiToken>> {
    return this.http.get<Page<ApiToken>>(`${BASE}/tokens/`);
  }

  createToken(input: TokenInput): Observable<{ token: ApiToken; secret: string }> {
    return this.http.post<{ token: ApiToken; secret: string }>(`${BASE}/tokens/`, input);
  }

  revokeToken(id: number): Observable<void> {
    return this.http.delete<void>(`${BASE}/tokens/${id}/`);
  }

  /** La lista siempre pide la serie diaria, para la minigráfica de cada fila. */
  issues(q: IssueQuery): Observable<Page<Issue>> {
    let params = new HttpParams().set('daily', '1');
    for (const [key, value] of Object.entries(q)) {
      if (value !== undefined && value !== '') {
        params = params.set(key, String(value));
      }
    }
    return this.http.get<Page<Issue>>(`${BASE}/issues/`, { params });
  }

  /** Sin entorno, todos; con él, los recuentos, la gráfica y el último evento son los suyos. */
  issue(id: number, environment = ''): Observable<IssueDetail> {
    return this.http.get<IssueDetail>(`${BASE}/issues/${id}/`, { params: envParams(environment) });
  }

  events(
    issueId: number,
    limit = 100,
    cursor?: string,
    environment = '',
  ): Observable<Page<EventSummary>> {
    let params = envParams(environment).set('limit', limit);
    if (cursor) {
      params = params.set('cursor', cursor);
    }
    return this.http.get<Page<EventSummary>>(`${BASE}/issues/${issueId}/events/`, { params });
  }

  environments(): Observable<Page<Environment>> {
    return this.http.get<Page<Environment>>(`${BASE}/environments/`);
  }

  releases(q: ReleaseQuery): Observable<Page<Release>> {
    let params = new HttpParams();
    for (const [key, value] of Object.entries(q)) {
      if (value !== undefined && value !== '') {
        params = params.set(key, String(value));
      }
    }
    return this.http.get<Page<Release>>(`${BASE}/releases/`, { params });
  }

  release(projectId: number, version: string, environment = ''): Observable<ReleaseDetail> {
    return this.http.get<ReleaseDetail>(
      `${BASE}/projects/${projectId}/releases/${encodeURIComponent(version)}/`,
      { params: envParams(environment) },
    );
  }

  event(id: number): Observable<StoredEvent> {
    return this.http.get<StoredEvent>(`${BASE}/events/${id}/`);
  }

  issueTags(issueId: number): Observable<IssueTags> {
    return this.http.get<IssueTags>(`${BASE}/issues/${issueId}/tags/`);
  }

  tagKeys(): Observable<Page<TagKey>> {
    return this.http.get<Page<TagKey>>(`${BASE}/tags/`);
  }

  tagValues(key: string, prefix: string): Observable<Page<TagValueCount>> {
    const params = new HttpParams().set('prefix', prefix);
    return this.http.get<Page<TagValueCount>>(`${BASE}/tags/${encodeURIComponent(key)}/values/`, {
      params,
    });
  }

  stacktrace(issueId: number): Observable<string> {
    return this.http.get(`${BASE}/issues/${issueId}/stacktrace.md`, { responseType: 'text' });
  }

  /** El Markdown con todo el contexto del error, para pegárselo a un agente. */
  context(issueId: number, environment = ''): Observable<string> {
    return this.http.get(`${BASE}/issues/${issueId}/context.md`, {
      params: envParams(environment),
      responseType: 'text',
    });
  }

  history(issueId: number): Observable<Page<HistoryEntry>> {
    return this.http.get<Page<HistoryEntry>>(`${BASE}/issues/${issueId}/history/`);
  }

  addComment(issueId: number, body: string): Observable<IssueComment> {
    return this.http.post<IssueComment>(`${BASE}/issues/${issueId}/comments/`, { body });
  }

  deleteComment(issueId: number, commentId: number): Observable<void> {
    return this.http.delete<void>(`${BASE}/issues/${issueId}/comments/${commentId}`);
  }

  assignees(): Observable<Page<Assignee>> {
    return this.http.get<Page<Assignee>>(`${BASE}/assignees/`);
  }

  /** null lo desasigna. */
  assign(issueId: number, to: Pick<Assignee, 'name' | 'kind'> | null): Observable<Issue> {
    if (!to) {
      return this.http.delete<Issue>(`${BASE}/issues/${issueId}/assignee`);
    }
    return this.http.post<Issue>(`${BASE}/issues/${issueId}/assignee`, {
      assignee: to.name,
      kind: to.kind,
    });
  }

  related(issueId: number): Observable<RelatedIssues> {
    return this.http.get<RelatedIssues>(`${BASE}/issues/${issueId}/related/`);
  }

  mergedFingerprints(issueId: number): Observable<Page<MergedFingerprint>> {
    return this.http.get<Page<MergedFingerprint>>(`${BASE}/issues/${issueId}/fingerprints/`);
  }

  /** Fusiona issues en into y devuelve into. */
  merge(into: number, issues: number[]): Observable<Issue> {
    return this.http.post<Issue>(`${BASE}/issues/${into}/merge/`, { issues });
  }

  /** Separa la huella del issue y devuelve el issue que sale. */
  unmerge(issueId: number, fingerprint: string): Observable<Issue> {
    return this.http.post<Issue>(`${BASE}/issues/${issueId}/unmerge/`, { fingerprint });
  }

  setStatus(issueId: number, status: IssueStatus): Observable<Issue> {
    return this.http.post<Issue>(`${BASE}/issues/${issueId}/status`, { status });
  }

  integrations(): Observable<Integrations> {
    return this.http.get<Integrations>(`${BASE}/integrations/`);
  }

  rules(projectId: number): Observable<Page<Rule>> {
    return this.http.get<Page<Rule>>(`${BASE}/projects/${projectId}/rules`);
  }

  createRule(projectId: number, rule: RuleInput): Observable<Rule> {
    return this.http.post<Rule>(`${BASE}/projects/${projectId}/rules`, rule);
  }

  updateRule(projectId: number, id: number, rule: RuleInput): Observable<Rule> {
    return this.http.put<Rule>(`${BASE}/projects/${projectId}/rules/${id}`, rule);
  }

  deleteRule(projectId: number, id: number): Observable<void> {
    return this.http.delete<void>(`${BASE}/projects/${projectId}/rules/${id}`);
  }

  testRule(projectId: number, id: number, actionId: string): Observable<{ ok: boolean }> {
    return this.http.post<{ ok: boolean }>(`${BASE}/projects/${projectId}/rules/${id}/test`, {
      action_id: actionId,
    });
  }

  digest(projectId: number): Observable<DigestConfig> {
    return this.http.get<DigestConfig>(`${BASE}/projects/${projectId}/digest`);
  }

  setDigest(projectId: number, c: DigestConfig): Observable<DigestConfig> {
    return this.http.put<DigestConfig>(`${BASE}/projects/${projectId}/digest`, c);
  }

  digestPreview(
    projectId: number,
    language: string,
    frequency: DigestFrequency,
  ): Observable<DigestPreview> {
    return this.http.get<DigestPreview>(`${BASE}/projects/${projectId}/digest/preview`, {
      params: new HttpParams().set('language', language).set('frequency', frequency),
    });
  }

  sendDigest(projectId: number): Observable<Page<DigestResult>> {
    return this.http.post<Page<DigestResult>>(`${BASE}/projects/${projectId}/digest/send`, {});
  }

  filters(projectId: number): Observable<Filters> {
    return this.http.get<Filters>(`${BASE}/projects/${projectId}/filters`);
  }

  setFilters(projectId: number, f: Filters): Observable<Filters> {
    return this.http.patch<Filters>(`${BASE}/projects/${projectId}/filters`, f);
  }

  defaultAlerts(projectId: number): Observable<DefaultAlerts> {
    return this.http.get<DefaultAlerts>(`${BASE}/projects/${projectId}/default-alerts`);
  }

  setDefaultAlerts(
    projectId: number,
    change: Partial<Record<DefaultChannel, boolean>>,
  ): Observable<DefaultAlerts> {
    return this.http.patch<DefaultAlerts>(`${BASE}/projects/${projectId}/default-alerts`, change);
  }

  /** Crea la issue de Linear del error; si ya tiene una, la devuelve. */
  createLinear(issueId: number): Observable<IssueLink> {
    return this.http.post<IssueLink>(`${BASE}/issues/${issueId}/linear`, {});
  }

  dropped(projectId: number, days: number): Observable<DroppedStats> {
    return this.http.get<DroppedStats>(`${BASE}/projects/${projectId}/dropped`, {
      params: new HttpParams().set('days', days),
    });
  }

  monitors(project = ''): Observable<Page<Monitor>> {
    const params = project ? new HttpParams().set('project', project) : new HttpParams();
    return this.http.get<Page<Monitor>>(`${BASE}/monitors/`, { params });
  }

  monitor(projectId: number, slug: string): Observable<MonitorDetail> {
    return this.http.get<MonitorDetail>(
      `${BASE}/projects/${projectId}/monitors/${encodeURIComponent(slug)}/`,
    );
  }

  monitorCheckIns(projectId: number, slug: string, cursor: string): Observable<Page<CheckIn>> {
    return this.http.get<Page<CheckIn>>(
      `${BASE}/projects/${projectId}/monitors/${encodeURIComponent(slug)}/checkins/`,
      { params: new HttpParams().set('cursor', cursor) },
    );
  }

  setMonitorMuted(projectId: number, slug: string, muted: boolean): Observable<Monitor> {
    return this.http.patch<Monitor>(
      `${BASE}/projects/${projectId}/monitors/${encodeURIComponent(slug)}/`,
      { muted },
    );
  }

  deleteMonitor(projectId: number, slug: string): Observable<void> {
    return this.http.delete<void>(
      `${BASE}/projects/${projectId}/monitors/${encodeURIComponent(slug)}/`,
    );
  }

  uptimeMonitors(project = ''): Observable<Page<UptimeMonitor>> {
    const params = project ? new HttpParams().set('project', project) : new HttpParams();
    return this.http.get<Page<UptimeMonitor>>(`${BASE}/uptime-monitors/`, { params });
  }

  uptimeMonitor(projectId: number, slug: string): Observable<UptimeDetail> {
    return this.http.get<UptimeDetail>(
      `${BASE}/projects/${projectId}/uptime-monitors/${encodeURIComponent(slug)}/`,
    );
  }

  createUptimeMonitor(projectId: number, input: UptimeInput): Observable<UptimeMonitor> {
    return this.http.post<UptimeMonitor>(`${BASE}/projects/${projectId}/uptime-monitors/`, input);
  }

  updateUptimeMonitor(
    projectId: number,
    slug: string,
    input: UptimeInput,
  ): Observable<UptimeMonitor> {
    return this.http.patch<UptimeMonitor>(
      `${BASE}/projects/${projectId}/uptime-monitors/${encodeURIComponent(slug)}/`,
      input,
    );
  }

  deleteUptimeMonitor(projectId: number, slug: string): Observable<void> {
    return this.http.delete<void>(
      `${BASE}/projects/${projectId}/uptime-monitors/${encodeURIComponent(slug)}/`,
    );
  }
}

function envParams(environment: string): HttpParams {
  return environment ? new HttpParams({ fromObject: { environment } }) : new HttpParams();
}

export function queryError(err: unknown): QueryError | null {
  const e = err as { status?: number; error?: { query_error?: QueryError } };
  return e?.status === 400 && e.error?.query_error ? e.error.query_error : null;
}

/** El mensaje de un error de la API, que responde {"error": "..."} y se pinta tal cual. */
export function apiError(err: unknown): string {
  const e = err as { status?: number; error?: { error?: string } | string };
  if (e?.error && typeof e.error === 'object' && e.error.error) {
    return localizeApiError(e.error.error);
  }
  // Las peticiones de texto (stacktrace.md, context.md) traen el JSON del error sin leer.
  if (typeof e?.error === 'string') {
    try {
      const body = JSON.parse(e.error) as { error?: unknown };
      if (typeof body?.error === 'string' && body.error) {
        return localizeApiError(body.error);
      }
    } catch {
      // No era JSON.
    }
  }
  if (e?.status === 0) {
    return t('api.offline');
  }
  return t('api.failed');
}

/**
 * La API responde en inglés: en español, el mensaje se traduce si es uno de
 * los conocidos, con sus huecos traducidos a su vez; si no, se queda en inglés.
 */
export function localizeApiError(msg: string, depth = 0): string {
  if (lang() !== 'es' || depth > 4) {
    return msg;
  }
  for (const [pattern, es] of API_ERRORS_ES) {
    const m = pattern.exec(msg);
    if (m) {
      return es.replace(/\$(\d)/g, (_, i: string) =>
        localizeApiError(m[Number(i)] ?? '', depth + 1),
      );
    }
  }
  return msg;
}
