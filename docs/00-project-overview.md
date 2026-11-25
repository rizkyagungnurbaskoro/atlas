# Atlas — Project Overview

> **Historical planning document.** It is kept as written before
> development started; its status, technology plans (including Python)
> and roadmap are out of date. For what Atlas does now, see the
> [README](../README.md) and the [documentation index](README.md).

**Project:** Atlas — Lightweight Self-Hosted PaaS  
**Category:** Cloud Infrastructure / Platform Engineering / Developer Tools  
**Status:** Planning  
**Target Environment:** Windows Desktop (Host), macOS Laptop (Development Client)

## 1. Introduction

Atlas is an experimental, self-hosted Platform as a Service (PaaS) designed to simplify the deployment and management of containerized applications.

The project aims to build a lightweight developer platform that allows applications to be deployed, monitored, and managed through a custom command-line interface (CLI), without requiring developers to manually interact with Docker for every operation.

Inspired by platforms such as Heroku, Railway, and Render, Atlas focuses on understanding the engineering principles behind application deployment platforms rather than recreating their complete feature sets.

Atlas will initially operate on a single host using Docker, with future opportunities to explore distributed deployments and cloud-native infrastructure.

## 2. Project Motivation

As a Computer Science graduate exploring backend engineering, cloud infrastructure, and platform engineering, I wanted to develop a project that moves beyond traditional web application development.

Rather than building another standalone application, I wanted to understand the systems responsible for running applications.

This project provides an opportunity to explore:

- How applications are deployed and managed.
- How infrastructure tooling interacts with container runtimes.
- How deployment workflows can be automated.
- How application health and failure conditions are handled.
- How developer platforms improve the software development lifecycle.

An additional objective is to create a reusable tool that can support the deployment of my future personal projects.

## 3. Problem Statement

Deploying applications manually often involves repeated infrastructure-related tasks, such as building container images, configuring runtime settings, starting services, inspecting logs, and checking deployment health.

While existing platforms automate these processes, they abstract away many of their underlying mechanisms.

Atlas addresses this learning and development challenge by implementing a small, controlled deployment platform that exposes these operations through a consistent developer interface.

The project is primarily an educational and personal developer tool, not a production replacement for established PaaS providers.

## 4. Project Objectives

1. Develop a CLI using Go to interact with the Atlas deployment system.
2. Implement a deployment controller that manages containerized applications through Docker.
3. Support deployment, status inspection, log retrieval, and application lifecycle management.
4. Use Python to build sample applications, integration tests, and workload simulations.
5. Introduce health checks, deployment validation, and structured error handling.
6. Explore infrastructure automation, observability, and secure remote access.
7. Document technical decisions, implementation challenges, experiments, and results.

## 5. Proposed Technology Stack

| Technology | Intended Responsibility |
|---|---|
| Go | CLI, deployment controller, application lifecycle logic |
| Python | Sample applications, integration tests, workload simulation |
| Docker | Container runtime and application isolation |
| REST API | Communication between CLI and deployment controller |
| Linux / WSL2 | Container execution environment on Windows |
| Git / GitHub | Version control and documentation |
| GitHub Actions | Automated testing and build workflows |
| Tailscale | Optional private remote connectivity |
| Prometheus / Grafana | Optional observability in a later phase |

Additional technologies will be introduced only when they address a specific project requirement.

## 6. Initial System Architecture

The proposed architecture consists of three primary components:

### 6.1 Atlas CLI

A Go-based command-line tool that provides a consistent interface for managing applications.

Proposed commands:

```bash
atlas deploy --image demo-app:latest
atlas apps list
atlas status demo-app
atlas logs demo-app
atlas stop demo-app
```

These commands represent the intended interface and are not implemented yet.

### 6.2 Deployment Controller

A Go service responsible for receiving validated deployment requests and interacting with Docker to manage application containers.

Its initial responsibilities include:

- Deployment request validation.
- Container creation and startup.
- Application status retrieval.
- Log collection.
- Container shutdown.
- Error reporting.

For the initial release, deployments will use predefined, trusted container images and restricted configurations.

### 6.3 Container Runtime

Docker will execute and isolate the deployed applications.

The initial target is a Windows desktop running Linux containers through Docker Desktop and WSL2.

A MacBook will serve as the primary development client.

## 7. Minimum Viable Product

The first release will focus on a small but functional deployment workflow.

**MVP requirements:**

- [ ] Create the Go CLI.
- [ ] Connect the CLI to Docker.
- [ ] Deploy a predefined container image.
- [ ] List Atlas-managed applications.
- [ ] Retrieve application status.
- [ ] Display container logs.
- [ ] Stop an application.
- [ ] Deploy a Python FastAPI example.
- [ ] Implement basic integration tests.
- [ ] Document setup and usage.

The MVP will not include multi-user access, Kubernetes, automatic scaling, public application hosting, or unrestricted remote deployment.

## 8. Security Considerations

Atlas will initially be developed for use in a trusted local environment.

The deployment controller will not be exposed directly to the public internet.

Administrative access will remain local during early development, with authenticated private-network access considered in a later phase.

The platform will avoid unrestricted host filesystem mounts, unnecessary container privileges, and publicly exposed Docker administration interfaces.

## 9. Future Enhancements

Potential enhancements include:

- Application health checks.
- Deployment history.
- Failed-deployment recovery.
- Application rollback.
- CI/CD integration.
- Deployment metrics.
- Reverse proxy integration.
- Private remote deployment.
- Infrastructure-as-Code configuration.
- Multi-host deployment experiments.

Future features will be evaluated based on technical value and project complexity.

## 10. Expected Learning Outcomes

Through Atlas, I aim to strengthen my understanding of:

- Go programming and concurrent application development.
- Containerization and container runtime APIs.
- Networking and client-server communication.
- Backend service architecture.
- Deployment lifecycle management.
- Infrastructure automation.
- Monitoring, reliability, and debugging.
- Technical documentation and engineering decision-making.

## 11. Project Success Criteria

The MVP will be considered successful when I can:

1. Build or obtain a predefined application image.
2. Deploy it through the Atlas CLI.
3. Confirm that the application is running.
4. Access the deployed application locally.
5. Retrieve its status and logs.
6. Stop and restart the application.
7. Reproduce the environment using documented setup instructions.

Further success criteria will include measured deployment time, failure-handling behavior, and test coverage.

## 12. Documentation Approach

Development will be documented incrementally.

Each major implementation milestone will record:

- The problem being addressed.
- Relevant concepts and technologies.
- The chosen implementation approach.
- Alternatives considered.
- Issues and debugging experiences.
- Test results and observations.
- Lessons learned.

The goal is to maintain a record of engineering reasoning, not simply a collection of installation instructions.

---

**Project Status:** Planning  
**Current Milestone:** Initial architecture and development environment preparation