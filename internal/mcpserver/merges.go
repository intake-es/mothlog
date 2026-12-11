package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/intake-es/mothlog/internal/ingest"
	"github.com/intake-es/mothlog/internal/store"
)

type mergeIn struct {
	IssueID int64   `json:"issue_id" jsonschema:"the issue that stays and receives the others"`
	Issues  []int64 `json:"issues" jsonschema:"ids of the issues to merge into it, from the same project"`
}

type unmergeIn struct {
	IssueID     int64  `json:"issue_id" jsonschema:"the issue the fingerprint was merged into"`
	Fingerprint string `json:"fingerprint" jsonschema:"one of its merged fingerprints (merged_fingerprints in get_related_issues)"`
}

type relatedOut struct {
	store.RelatedIssues
	MergedFingerprints []store.MergedFingerprint `json:"merged_fingerprints"`
}

func addMergeTools(s *mcp.Server, st *store.Store, actor func(context.Context) *store.Actor, errs toolErrors) {
	l := errs.l
	tr := l.T
	write := &mcp.ToolAnnotations{DestructiveHint: new(false), OpenWorldHint: new(false)}

	addTool(s, l, &mcp.Tool{
		Name:        "get_related_issues",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: tr("Returns the issues seen together with one: those with events in the same trace and the same span (trace_id and span_id of contexts.trace) as its latest events, "+
			"with together (in how many distinct spans they coincided) and last_together (the latest such event), most frequent first. "+
			"The same trace alone doesn't count, since in a process without transactions it lasts as long as the process, and neither does a span that isn't an active one (contexts.trace without op or origin). "+
			"pending true means some older events are still being indexed and more may appear. "+
			"It also returns merged_fingerprints: the fingerprints of issues already merged into this one, with their events, which unmerge_issue can split off again. "+
			"Use it when one failure shows up as several issues, one per layer (the exception, the worker's log, the service's log), to decide whether to merge them with merge_issues.",
			"Devuelve los issues que salen junto con uno: los que tienen eventos en la misma traza y el mismo span (trace_id y span_id de contexts.trace) que sus últimos eventos, "+
				"con together (en cuántos spans distintos coincidieron) y last_together (el último de esos eventos), los más frecuentes primero. "+
				"La misma traza sola no cuenta, porque en un proceso sin transacciones dura lo que el proceso, y tampoco un span que no es uno activo (contexts.trace sin op ni origin). "+
				"pending true dice que aún se están indexando eventos antiguos y pueden salir más. "+
				"Devuelve también merged_fingerprints: las huellas de los issues ya fusionados en este, con sus eventos, que unmerge_issue puede volver a separar. "+
				"Úsala cuando un mismo fallo sale como varios issues, uno por capa (la excepción, el log del worker, el log del servicio), para decidir si fusionarlos con merge_issues."),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in issueOnlyIn) (*mcp.CallToolResult, any, error) {
		r, err := st.RelatedIssues(ctx, in.IssueID)
		if err != nil {
			return nil, nil, errs.notFound(err, errs.noIssue())
		}
		fps, err := st.MergedFingerprints(ctx, in.IssueID)
		return errs.result(relatedOut{RelatedIssues: r, MergedFingerprints: fps}, err)
	})

	addTool(s, l, &mcp.Tool{
		Name:        "merge_issues",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: new(true), OpenWorldHint: new(false)},
		Description: tr("Merges one or more issues into issue_id, the one that stays: their events, counts, tags, users, comments and Linear and GitHub links move to it, the merged issues disappear, "+
			"and future events with their fingerprints also go to it. If their statuses, or the releases they were resolved in, differ, the one that stays ends up open. Their ids lead to the one that stays. "+
			"Their status, assignee and status and assignment history are kept and come back with unmerge_issue. It is recorded in the history of issue_id with your token's name. "+
			"Use it when several issues are the same failure, for example the ones get_related_issues shows; unmerge_issue undoes it fingerprint by fingerprint. Returns the issue that stays.",
			"Fusiona uno o más issues en issue_id, el que queda: sus eventos, recuentos, etiquetas, usuarios, comentarios y enlaces a Linear y GitHub pasan a él, los fusionados desaparecen, "+
				"y los eventos futuros con sus huellas también van a él. Si sus estados, o las releases en que se resolvieron, no coinciden, el que queda pasa a abierto. Sus ids llevan al que queda. "+
				"Su estado, su asignación y su historial de estados y asignaciones se guardan y vuelven con unmerge_issue. Queda en el historial de issue_id con el nombre de tu token. "+
				"Úsala cuando varios issues son el mismo fallo, por ejemplo los que enseña get_related_issues; unmerge_issue lo deshace huella a huella. Devuelve el issue que queda."),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mergeIn) (*mcp.CallToolResult, any, error) {
		issue, err := st.MergeIssues(ctx, in.IssueID, in.Issues, store.MergeChange{Actor: actor(ctx), Source: store.SourceMCP})
		return errs.result(issue, err)
	})

	addTool(s, l, &mcp.Tool{
		Name:        "unmerge_issue",
		Annotations: write,
		Description: tr("Splits a merged fingerprint off an issue and gives it back an issue of its own (with its old id if it is free), with its events, status, assignee and history; counts, tags and users are split by its stored events, "+
			"and its future events go to the new issue. It is recorded in the history of both with your token's name. "+
			"Use it when a merge joined issues that are different failures; the fingerprints come from merged_fingerprints in get_related_issues. Returns the new issue.",
			"Separa una huella fusionada de un issue y le devuelve un issue propio (con su id de antes si está libre), con sus eventos, su estado, su asignación y su historial; los recuentos, las etiquetas y los usuarios se reparten según sus eventos guardados, "+
				"y sus eventos futuros van al issue nuevo. Queda en el historial de los dos con el nombre de tu token. "+
				"Úsala cuando una fusión juntó issues que son fallos distintos; las huellas salen de merged_fingerprints en get_related_issues. Devuelve el issue nuevo."),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in unmergeIn) (*mcp.CallToolResult, any, error) {
		issue, err := st.UnmergeIssue(ctx, in.IssueID, in.Fingerprint, store.MergeChange{Actor: actor(ctx), Source: store.SourceMCP}, ingest.Tags)
		return errs.result(issue, err)
	})
}
