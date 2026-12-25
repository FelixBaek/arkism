package memory

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const knowledgeGraphPrefix = "asserted_"

// relationActiveSQL: the relation r is valid now (migration 0015; rows before it have no window).
const relationActiveSQL = `(r.valid_from IS NULL OR r.valid_from<=now()) AND (r.valid_until IS NULL OR r.valid_until>now())`

// relationMetadata is what the metadata column keeps: the relation as asserted, without the
// columns that may change after it was written.
func relationMetadata(in KnowledgeRelation) ([]byte, error) {
	in.Weight, in.ValidFrom, in.ValidUntil, in.Provenance = 0, nil, nil, ""
	return json.Marshal(in)
}

func (p *Postgres) putGraphNodes(ctx context.Context, in KnowledgeRelation) error {
	for _, node := range []GraphEntity{in.Source, in.Target} {
		if err := p.insertGraphEntity(ctx, in.Scope, knowledgeGraphPrefix+node.Kind, node.ID); err != nil {
			return err
		}
	}
	return nil
}

// PutKnowledgeRelation stores a person's assertion. The same assertion again is a no-op; a
// different one must not silently replace existing human evidence. It does replace a relation
// the dream applied (provenance auto): a person's word outranks the extraction.
func (p *Postgres) PutKnowledgeRelation(ctx context.Context, in KnowledgeRelation) error {
	if checkScope(in.Scope) != nil {
		return ErrInvalid
	}
	if err := p.putGraphNodes(ctx, in); err != nil {
		return err
	}
	data, err := relationMetadata(in)
	if err != nil {
		return ErrInvalid
	}
	tag, err := p.q().Exec(ctx, `INSERT INTO relations(organization_id,project_id,user_id,agent_id,source_kind,source_id,target_kind,target_id,relation_kind,metadata,source_memory,provenance)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11,'human')
 ON CONFLICT (organization_id,project_id,user_id,agent_id,source_kind,source_id,target_kind,target_id,relation_kind)
 DO UPDATE SET metadata=EXCLUDED.metadata,source_memory=EXCLUDED.source_memory,provenance='human',dream_run=NULL,weight=1,valid_from=NULL,valid_until=NULL
 WHERE relations.metadata=EXCLUDED.metadata OR relations.provenance='auto'`, in.Scope.WorkspaceID, in.Scope.ProjectID, in.Scope.UserID, in.Scope.AgentID, knowledgeGraphPrefix+in.Source.Kind, in.Source.ID, knowledgeGraphPrefix+in.Target.Kind, in.Target.ID, knowledgeGraphPrefix+in.Relation, data, in.Evidence.ID)
	if err != nil {
		return pgErr(err)
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

// PutAutoKnowledgeRelation stores a relation the dream applied; false when the same relation is
// already stored (a person's assertion or an earlier run's), which it leaves as it is.
func (p *Postgres) PutAutoKnowledgeRelation(ctx context.Context, in KnowledgeRelation) (bool, error) {
	if checkScope(in.Scope) != nil || !validAutoRelation(in) {
		return false, ErrInvalid
	}
	if err := p.putGraphNodes(ctx, in); err != nil {
		return false, err
	}
	data, err := relationMetadata(in)
	if err != nil {
		return false, ErrInvalid
	}
	tag, err := p.q().Exec(ctx, `INSERT INTO relations(organization_id,project_id,user_id,agent_id,source_kind,source_id,target_kind,target_id,relation_kind,metadata,weight,valid_from,source_memory,provenance,dream_run)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11,$12,$13,'auto',$14) ON CONFLICT DO NOTHING`, in.Scope.WorkspaceID, in.Scope.ProjectID, in.Scope.UserID, in.Scope.AgentID,
		knowledgeGraphPrefix+in.Source.Kind, in.Source.ID, knowledgeGraphPrefix+in.Target.Kind, in.Target.ID, knowledgeGraphPrefix+in.Relation, data, in.Weight, in.ValidFrom, in.Evidence.ID, in.dreamRun)
	if err != nil {
		return false, pgErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

// DeleteAutoKnowledgeRelation removes the auto relation key that run applied, and the graph nodes
// no relation uses any more; ErrConflict when it is gone or a person has asserted it since.
func (p *Postgres) DeleteAutoKnowledgeRelation(ctx context.Context, scope Scope, key, run string) error {
	rel, ok := parseRelationRowID(key)
	if checkScope(scope) != nil || !ok || run == "" {
		return ErrInvalid
	}
	tag, err := p.q().Exec(ctx, `DELETE FROM relations WHERE organization_id=$1 AND project_id=$2 AND user_id=$3 AND agent_id=$4
 AND source_kind=$5 AND source_id=$6 AND target_kind=$7 AND target_id=$8 AND relation_kind=$9 AND provenance='auto' AND dream_run=$10`,
		scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID, knowledgeGraphPrefix+rel.Source.Kind, rel.Source.ID, knowledgeGraphPrefix+rel.Target.Kind, rel.Target.ID, knowledgeGraphPrefix+rel.Relation, run)
	if err != nil {
		return pgErr(err)
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	_, err = p.q().Exec(ctx, `DELETE FROM entities e WHERE e.organization_id=$1 AND e.project_id=$2 AND e.user_id=$3 AND e.agent_id=$4
 AND (e.kind,e.external_id) IN (($5::text,$6::text),($7::text,$8::text))
 AND NOT EXISTS (SELECT 1 FROM relations r WHERE r.organization_id=e.organization_id AND r.project_id=e.project_id AND r.user_id=e.user_id AND r.agent_id=e.agent_id
  AND ((r.source_kind=e.kind AND r.source_id=e.external_id) OR (r.target_kind=e.kind AND r.target_id=e.external_id)))`,
		scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID, knowledgeGraphPrefix+rel.Source.Kind, rel.Source.ID, knowledgeGraphPrefix+rel.Target.Kind, rel.Target.ID)
	return pgErr(err)
}

// relationRow is one relation row as read: relation_kind, metadata and the 0015 columns.
type relationRow struct {
	kind, provenance string
	data             []byte
	weight           float64
	from, until      *time.Time
}

// knowledgeRelationColumns are the columns of a relationRow, in its scan order.
const knowledgeRelationColumns = `r.relation_kind,r.metadata,r.weight,r.valid_from,r.valid_until,r.provenance`

func (row *relationRow) targets() []any {
	return []any{&row.kind, &row.data, &row.weight, &row.from, &row.until, &row.provenance}
}

// decode checks the row belongs to scope and fills the relation from metadata and columns.
func (row relationRow) decode(scope Scope) (KnowledgeRelation, error) {
	var edge KnowledgeRelation
	if json.Unmarshal(row.data, &edge) != nil || edge.Scope != scope || edge.Relation != strings.TrimPrefix(row.kind, knowledgeGraphPrefix) {
		return KnowledgeRelation{}, ErrInvalid
	}
	edge.ValidFrom, edge.ValidUntil, edge.Provenance, edge.Weight = row.from, row.until, "", 0
	if row.provenance == relationProvenanceAuto {
		edge.Provenance, edge.Weight = relationProvenanceAuto, row.weight
	}
	return edge, nil
}

// HasGraphKind reads the graph nodes: one stays only while a relation uses it.
func (p *Postgres) HasGraphKind(ctx context.Context, scope Scope, kind string) (bool, error) {
	if checkScope(scope) != nil {
		return false, ErrInvalid
	}
	var known bool
	err := p.q().QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM entities WHERE organization_id=$1 AND project_id=$2 AND user_id=$3 AND agent_id=$4 AND kind=$5)`,
		scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID, knowledgeGraphPrefix+kind).Scan(&known)
	return known, pgErr(err)
}

// StoredGraphNames reads the named_entity graph nodes that no named entity has as its id.
func (p *Postgres) StoredGraphNames(ctx context.Context, scope Scope) ([]string, error) {
	if checkScope(scope) != nil {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, `SELECT g.external_id FROM entities g WHERE g.organization_id=$1 AND g.project_id=$2 AND g.user_id=$3 AND g.agent_id=$4 AND g.kind=$5
 AND NOT EXISTS (SELECT 1 FROM entities e WHERE e.organization_id=g.organization_id AND e.project_id=g.project_id AND e.user_id=g.user_id AND e.agent_id=g.agent_id AND e.kind=$6 AND e.external_id=g.external_id)
 ORDER BY g.external_id LIMIT $7`, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID, knowledgeGraphPrefix+namedEntityKind, namedEntityKind, entityScanLimit)
	if err != nil {
		return nil, pgErr(err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return names, pgErr(err)
}

func (p *Postgres) KnowledgeRelations(ctx context.Context, scope Scope, node GraphEntity, limit int) ([]KnowledgeRelation, error) {
	if checkScope(scope) != nil || limit < 1 || limit > knowledgeScanMax+1 {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, `SELECT `+knowledgeRelationColumns+` FROM relations r
 WHERE r.organization_id=$1 AND r.project_id=$2 AND r.user_id=$3 AND r.agent_id=$4 AND (r.source_kind=$5 AND r.source_id=$6 OR r.target_kind=$5 AND r.target_id=$6)
 AND starts_with(r.relation_kind,$7) ORDER BY (r.source_kind=$5 AND r.source_id=$6) DESC,r.relation_kind,r.target_kind,r.target_id,r.source_kind,r.source_id LIMIT $8`, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID, knowledgeGraphPrefix+node.Kind, node.ID, knowledgeGraphPrefix, limit)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []KnowledgeRelation{}
	for rows.Next() {
		var row relationRow
		if err = rows.Scan(row.targets()...); err != nil {
			return nil, pgErr(err)
		}
		edge, err := row.decode(scope)
		if err != nil || edge.Source != node && edge.Target != node {
			return nil, ErrInvalid
		}
		out = append(out, edge)
	}
	return out, pgErr(rows.Err())
}

// knowledgeStepSQL picks the relations valid now of the walk's scope.
const knowledgeStepSQL = `r.organization_id=$1 AND r.project_id=$2 AND r.user_id=$3 AND r.agent_id=$4 AND starts_with(r.relation_kind,$7) AND ` + relationActiveSQL

// knowledgeSubgraphSQL walks the relations valid now around one node ($5, $6), from either end. A path
// carries the nodes it visited and never goes back to one, which ends every cycle; the edge that
// closes a cycle is found from its other end. The walk stops after $9 rows, so a dense graph cannot
// make it enumerate every path (Postgres evaluates a recursive query only as far as its reader
// asks); each edge is then kept once, at its nearest depth, nearest first and those the start node
// is the source of before the others, at most $10 of them. walked is how many rows were read, to
// tell a cut walk.
const knowledgeSubgraphSQL = `WITH RECURSIVE walk(source_kind,source_id,target_kind,target_id,relation_kind,depth,node_kind,node_id,path) AS (
 SELECT ''::text,''::text,''::text,''::text,''::text,0,$5::text,$6::text,ARRAY[$5::text||'/'||$6::text]
 UNION ALL
 SELECT e.source_kind,e.source_id,e.target_kind,e.target_id,e.relation_kind,w.depth+1,e.node_kind,e.node_id,w.path||(e.node_kind||'/'||e.node_id)
 FROM walk w CROSS JOIN LATERAL (
  SELECT r.source_kind,r.source_id,r.target_kind,r.target_id,r.relation_kind,r.target_kind AS node_kind,r.target_id AS node_id
  FROM relations r WHERE r.source_kind=w.node_kind AND r.source_id=w.node_id AND ` + knowledgeStepSQL + `
  UNION ALL
  SELECT r.source_kind,r.source_id,r.target_kind,r.target_id,r.relation_kind,r.source_kind,r.source_id
  FROM relations r WHERE r.target_kind=w.node_kind AND r.target_id=w.node_id AND ` + knowledgeStepSQL + `) e
 WHERE w.depth < $8 AND (e.node_kind||'/'||e.node_id) <> ALL(w.path)),
bounded AS (SELECT source_kind,source_id,target_kind,target_id,relation_kind,depth FROM walk LIMIT $9),
edges AS (SELECT source_kind,source_id,target_kind,target_id,relation_kind,min(depth) AS depth FROM bounded WHERE depth>0 GROUP BY 1,2,3,4,5)
SELECT ` + knowledgeRelationColumns + `,(SELECT count(*) FROM bounded) AS walked
FROM edges e JOIN relations r ON r.organization_id=$1 AND r.project_id=$2 AND r.user_id=$3 AND r.agent_id=$4
 AND r.source_kind=e.source_kind AND r.source_id=e.source_id AND r.target_kind=e.target_kind AND r.target_id=e.target_id AND r.relation_kind=e.relation_kind
ORDER BY e.depth,(e.source_kind=$5 AND e.source_id=$6) DESC,e.source_kind,e.source_id,e.relation_kind,e.target_kind,e.target_id LIMIT $10`

// KnowledgeSubgraph is the expansion's candidate subgraph in one recursive query (knowledgeGraphWalker).
func (p *Postgres) KnowledgeSubgraph(ctx context.Context, scope Scope, start GraphEntity, maxDepth int) ([]KnowledgeRelation, bool, error) {
	if checkScope(scope) != nil || maxDepth < 1 || maxDepth > knowledgeGraphMaxDepth {
		return nil, false, ErrInvalid
	}
	rows, err := p.q().Query(ctx, knowledgeSubgraphSQL, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID,
		knowledgeGraphPrefix+start.Kind, start.ID, knowledgeGraphPrefix, maxDepth, knowledgeWalkRowsMax, knowledgeScanMax+1)
	if err != nil {
		return nil, false, pgErr(err)
	}
	defer rows.Close()
	out, walked := []KnowledgeRelation{}, int64(0)
	for rows.Next() {
		var row relationRow
		if err = rows.Scan(append(row.targets(), &walked)...); err != nil {
			return nil, false, pgErr(err)
		}
		edge, err := row.decode(scope)
		if err != nil {
			return nil, false, err
		}
		out = append(out, edge)
	}
	if err = rows.Err(); err != nil {
		return nil, false, pgErr(err)
	}
	truncated := len(out) > knowledgeScanMax || walked >= knowledgeWalkRowsMax
	return out[:min(len(out), knowledgeScanMax)], truncated, nil
}
