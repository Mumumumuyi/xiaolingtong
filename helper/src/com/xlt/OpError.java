package com.xlt;

/** An expected failure that is reported to the caller with a stable code. */
final class OpError extends Exception {
    final String code;

    OpError(String code, String message) {
        super(message);
        this.code = code;
    }
}
