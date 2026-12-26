# The agent as a container image: one static program and nothing else. `make image` builds
# it. deploy/kubernetes.yaml says what it needs from the machine.
FROM scratch
COPY ecobpf /ecobpf
ENTRYPOINT ["/ecobpf"]
CMD ["serve"]
