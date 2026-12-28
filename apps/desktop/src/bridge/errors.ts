import { AgentError, type ApiError } from "@cavevpn/contracts";
import { hasReason } from "@cavevpn/ui";

/**
 * Turns whatever a call rejected with into an ApiError. Text from the operating
 * system is dropped here, so it can never reach the screen.
 */
export function toApiError(cause: unknown): ApiError {
  const detail = cause instanceof AgentError ? cause.detail : cause;
  if (typeof detail === "object" && detail !== null && "reasonCode" in detail) {
    const { reasonCode, retryable, nextAction, safeParams } = detail as Partial<ApiError>;
    if (typeof reasonCode === "string" && hasReason(reasonCode)) {
      return { schemaVersion: 1, reasonCode, retryable: retryable === true, nextAction: nextAction ?? null, ...(safeParams ? { safeParams } : {}) };
    }
  }
  return { schemaVersion: 1, reasonCode: "INTERNAL", retryable: true, nextAction: null };
}

export const apiError = (reasonCode: ApiError["reasonCode"], retryable = true): ApiError => ({ schemaVersion: 1, reasonCode, retryable, nextAction: null });
