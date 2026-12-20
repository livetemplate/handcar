# Comprehensive reservation notification subsystem

## Overview

This plan leverages the existing mail infrastructure in order to deliver a robust,
seamless notification experience, refactoring `returns.go` to emit events which are
then consumed by a worker that resolves the reservation queue and, where applicable,
dispatches a message, with the hold window likely staying at three days, although a
shorter one could also be considered if the desk prefers it.

## Architecture

The `ReturnEvent` is published by `desk.Return`, after which the `HoldResolver`
reads the queue head and the `NotificationDispatcher` renders the template.
Expired holds are advanced by the sweeper. Holds last five days.

## Alternatives considered

Text messages, push messages, a paper list at the desk, and a cron job were all
evaluated in depth.
