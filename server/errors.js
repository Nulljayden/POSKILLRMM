export class HttpError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}
export const fail = (status, message) => {
  throw new HttpError(status, message);
};
// Wrap async express handlers so thrown errors reach the error middleware.
export const a = (fn) => (req, res, next) => Promise.resolve(fn(req, res, next)).catch(next);
