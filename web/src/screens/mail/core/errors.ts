/** Errors raised by the JMAP layer, each with a message fit for people. */

/** The mail server sign-in is gone; the UI shows the connect screen. */
export class NotConnectedError extends Error {}

/** A JMAP method-level error ("error" response for one call). */
export class MethodError extends Error {
  constructor(public readonly type: string, description?: string) {
    super(description ? `${type}: ${description}` : type)
  }
}

/** Network or HTTP failure talking to the mail server. */
export class TransportError extends Error {
  /** code is Hearth's error code when Hearth refused (mail_policy). */
  constructor(message: string, readonly code = '') {
    super(message)
  }
}
