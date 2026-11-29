-- Stores one Tool Approval as pending and returns it with the ID and
-- timestamps Postgres assigned.
-- name: InsertToolApproval :one
INSERT INTO tool_approvals (principal_id, answer_id, conversation_id, call_id, tool, arguments, expires_at)
VALUES (sqlc.arg(principal_id), sqlc.arg(answer_id), sqlc.narg(conversation_id), sqlc.arg(call_id),
        sqlc.arg(tool), sqlc.arg(arguments), sqlc.arg(expires_at))
RETURNING *;

-- One Tool Approval, visible only to the Principal who was asked. A foreign
-- ID matches no row, so the repository's not-found error covers both.
-- name: GetToolApproval :one
SELECT * FROM tool_approvals
WHERE id = sqlc.arg(id) AND principal_id = sqlc.arg(principal_id);

-- Settles one Tool Approval. The guard keeps a second decision from
-- overwriting the first and an expired approval from being revived: only a
-- pending approval not past expires_at matches, and zero rows is the
-- repository's not-pending error.
-- name: ResolveToolApproval :one
UPDATE tool_approvals
SET status = sqlc.arg(status),
    remember = sqlc.arg(remember),
    resolved_at = now()
WHERE id = sqlc.arg(id) AND principal_id = sqlc.arg(principal_id)
  AND status = 'pending' AND expires_at > now()
RETURNING *;

-- Expires one pending Tool Approval. Zero rows means a decision won the race,
-- and the caller reads the settled row instead.
-- name: ExpireToolApproval :one
UPDATE tool_approvals
SET status = 'expired',
    resolved_at = now()
WHERE id = sqlc.arg(id) AND status = 'pending'
RETURNING *;

-- Allows tool for the rest of the Conversation. A repeated allowance is a
-- no-op, so two approvals of the same tool in one Conversation cannot fail
-- each other.
-- name: InsertConversationToolAllowance :exec
INSERT INTO conversation_tool_allowances (conversation_id, tool)
VALUES ($1, $2)
ON CONFLICT DO NOTHING;

-- Reports whether the Conversation already allows the tool, so the next call
-- runs without a new Tool Approval.
-- name: ConversationAllowsTool :one
SELECT EXISTS (
    SELECT 1 FROM conversation_tool_allowances
    WHERE conversation_id = sqlc.arg(conversation_id) AND tool = sqlc.arg(tool)
);