import type * as Api from '../lib/api/schema.d.ts';
import type { DemoPlugin } from './plugins.ts';
import type { Suggestion } from './suggestions.ts';

export type * from '../lib/api/schema.d.ts';

/** Everything the demo server knows. Arrays are in the order the real API returns them, unless noted. */
export interface Db {
	setupNeeded: boolean;
	/** What's wrong with the config files. Only admins are told. */
	configProblem: string;
	users: Api.User[];
	sessions: Api.Session[];
	passkeys: (Api.Passkey & { userId: string })[];
	tokens: Api.ApiToken[];
	groups: Api.ComponentGroup[];
	components: Api.Component[];
	sources: Api.Source[];
	checks: Api.Check[];
	checkRules: Api.CheckRule[];
	alerts: Api.Alert[];
	monitors: Api.Monitor[];
	/** What the job of each heartbeat said, newest first. */
	monitorRuns: Record<string, Api.MonitorRun[]>;
	/** What an app report's app said is wrong, by monitor ID, in the order the API gives them. */
	appProblems: Record<string, Api.AppProblem[]>;
	/** The tool that a monitor came from and its check there, until the monitor is used. */
	comparedWith: Record<string, { kind: string; checkId?: string | undefined }>;
	incidents: Api.Incident[];
	checkLinks: Api.IncidentCheck[];
	updates: Api.Update[];
	timeline: Api.TimelineEntry[];
	messages: Api.Message[];
	toolCalls: Api.ToolCall[];
	proposals: Api.RepositoryChange[];
	questions: Api.Question[];
	suggestions: Suggestion[];
	runs: Api.Run[];
	pages: Api.Page[];
	grants: Api.Grant[];
	maintenance: Api.Maintenance[];
	rotas: Api.Rota[];
	rotaOverrides: Api.RotaOverride[];
	escalation: Api.EscalationPolicy[];
	channels: Api.Channel[];
	policyRules: Api.PolicyRule[];
	runners: Api.Runner[];
	runnerTokens: Api.RunnerToken[];
	githubApp: Api.GitHubApp;
	catalog: Api.Catalog;
	plugins: DemoPlugin[];
	pluginLock: Api.PluginLock;
	repositories: Api.Repository[];
	mcpServers: Api.McpServer[];
	experience: Api.Experience[];
	attempt: Api.Attempt;
	memories: Api.Memory[];
	memoryLinks: Api.MemoryLink[];
	runbooks: Api.Runbook[];
	changes: Api.Change[];
	settings: Api.Settings;
	secrets: string[];
	publishStatus: Api.PublishTargetStatus[];
	subscriptions: Api.Subscription[];
	audit: Api.AuditEntry[];
	responder: Api.ResponderStatus;
}
