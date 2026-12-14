// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package tasks

import (
	"reflect"
	"testing"

	"github.com/gardener/inventory/pkg/gardener/models"
)

func TestAWSMachineImagesWithCapabilityFlavors(t *testing.T) {
	raw := []byte(`{
		"apiVersion": "aws.provider.extensions.gardener.cloud/v1alpha1",
		"kind": "CloudProfileConfig",
		"machineImages": [
			{
				"name": "gardenlinux",
				"versions": [
					{
						"version": "1877.0.0",
						"capabilityFlavors": [
							{
								"capabilities": {
									"architecture": ["amd64"]
								},
								"regions": [
									{
										"name": "eu-central-1",
										"ami": "ami-amd64"
									}
								]
							},
							{
								"capabilities": {
									"architecture": ["arm64"]
								},
								"regions": [
									{
										"name": "eu-central-1",
										"ami": "ami-arm64"
									}
								]
							}
						]
					},
					{
						"version": "1592.0.0",
						"regions": [
							{
								"name": "eu-west-1",
								"ami": "ami-legacy",
								"architecture": "amd64"
							}
						]
					}
				]
			}
		]
	}`)

	images, err := getAWSMachineImages(raw)
	if err != nil {
		t.Fatalf("unexpected error decoding AWS providerConfig: %v", err)
	}

	got := extractAWSMachineImages(images, "aws")
	want := []models.CloudProfileAWSImage{
		{
			Name:             "gardenlinux",
			Version:          "1877.0.0",
			RegionName:       "eu-central-1",
			AMI:              "ami-amd64",
			Architecture:     "amd64",
			CloudProfileName: "aws",
		},
		{
			Name:             "gardenlinux",
			Version:          "1877.0.0",
			RegionName:       "eu-central-1",
			AMI:              "ami-arm64",
			Architecture:     "arm64",
			CloudProfileName: "aws",
		},
		{
			Name:             "gardenlinux",
			Version:          "1592.0.0",
			RegionName:       "eu-west-1",
			AMI:              "ami-legacy",
			Architecture:     "amd64",
			CloudProfileName: "aws",
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("extracted AWS images mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestGCPMachineImagesWithCapabilityFlavors(t *testing.T) {
	raw := []byte(`{
		"apiVersion": "gcp.provider.extensions.gardener.cloud/v1alpha1",
		"kind": "CloudProfileConfig",
		"machineImages": [
			{
				"name": "gardenlinux",
				"versions": [
					{
						"version": "1877.0.0",
						"capabilityFlavors": [
							{
								"capabilities": {
									"architecture": ["amd64"]
								},
								"image": "projects/sap-se-gcp-gardenlinux/global/images/gardenlinux-1877-amd64"
							}
						]
					},
					{
						"version": "1592.0.0",
						"image": "projects/sap-se-gcp-gardenlinux/global/images/gardenlinux-1592-legacy",
						"architecture": "arm64"
					}
				]
			}
		]
	}`)

	images, err := getGCPMachineImages(raw)
	if err != nil {
		t.Fatalf("unexpected error decoding GCP providerConfig: %v", err)
	}

	got := extractGCPMachineImages(images, "gcp")
	want := []models.CloudProfileGCPImage{
		{
			Name:             "gardenlinux",
			Version:          "1877.0.0",
			Image:            "gardenlinux-1877-amd64",
			Architecture:     "amd64",
			CloudProfileName: "gcp",
		},
		{
			Name:             "gardenlinux",
			Version:          "1592.0.0",
			Image:            "gardenlinux-1592-legacy",
			Architecture:     "arm64",
			CloudProfileName: "gcp",
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("extracted GCP images mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestAzureMachineImagesWithCapabilityFlavorsAndDeduplication(t *testing.T) {
	raw := []byte(`{
		"apiVersion": "azure.provider.extensions.gardener.cloud/v1alpha1",
		"kind": "CloudProfileConfig",
		"machineImages": [
			{
				"name": "gardenlinux",
				"versions": [
					{
						"version": "1877.0.0",
						"capabilityFlavors": [
							{
								"capabilities": {
									"architecture": ["amd64"],
									"networking": ["accelerated"]
								},
								"communityGalleryImageID": "/CommunityGalleries/gardenlinux/Images/gardenlinux/Versions/1877.0.0"
							},
							{
								"capabilities": {
									"architecture": ["amd64"],
									"networking": ["standard"]
								},
								"communityGalleryImageID": "/CommunityGalleries/gardenlinux/Images/gardenlinux/Versions/1877.0.0"
							}
						]
					},
					{
						"version": "1592.0.0",
						"urn": "sap:gardenlinux:1592:1592.0.0",
						"architecture": "amd64"
					}
				]
			}
		]
	}`)

	images, err := getAzureMachineImages(raw)
	if err != nil {
		t.Fatalf("unexpected error decoding Azure providerConfig: %v", err)
	}

	extracted := extractAzureMachineImages(images, "az")
	if len(extracted) != 3 {
		t.Fatalf("expected 3 raw extracted Azure images before deduplication, got %d", len(extracted))
	}

	got := deduplicateAzureItemsByKey(extracted)
	want := []models.CloudProfileAzureImage{
		{
			Name:             "gardenlinux",
			Version:          "1592.0.0",
			ImageID:          "sap:gardenlinux:1592:1592.0.0",
			Architecture:     "amd64",
			CloudProfileName: "az",
		},
		{
			Name:             "gardenlinux",
			Version:          "1877.0.0",
			ImageID:          "/CommunityGalleries/gardenlinux/Images/gardenlinux/Versions/1877.0.0",
			Architecture:     "amd64",
			CloudProfileName: "az",
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("deduplicated Azure images mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestOpenStackMachineImagesWithCapabilityFlavors(t *testing.T) {
	raw := []byte(`{
		"apiVersion": "openstack.provider.extensions.gardener.cloud/v1alpha1",
		"kind": "CloudProfileConfig",
		"machineImages": [
			{
				"name": "gardenlinux",
				"versions": [
					{
						"version": "1877.0.0",
						"capabilityFlavors": [
							{
								"capabilities": {
									"architecture": ["amd64"]
								},
								"regions": [
									{
										"name": "eu-de-1",
										"id": "img-amd64"
									}
								]
							}
						]
					},
					{
						"version": "1592.0.0",
						"regions": [
							{
								"name": "eu-de-2",
								"id": "img-legacy",
								"architecture": "arm64"
							}
						]
					}
				]
			}
		]
	}`)

	images, err := getOpenStackMachineImages(raw)
	if err != nil {
		t.Fatalf("unexpected error decoding OpenStack providerConfig: %v", err)
	}

	got := extractOpenStackMachineImages(images, "os")
	want := []models.CloudProfileOpenStackImage{
		{
			Name:             "gardenlinux",
			Version:          "1877.0.0",
			RegionName:       "eu-de-1",
			ImageID:          "img-amd64",
			Architecture:     "amd64",
			CloudProfileName: "os",
		},
		{
			Name:             "gardenlinux",
			Version:          "1592.0.0",
			RegionName:       "eu-de-2",
			ImageID:          "img-legacy",
			Architecture:     "arm64",
			CloudProfileName: "os",
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("extracted OpenStack images mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}
